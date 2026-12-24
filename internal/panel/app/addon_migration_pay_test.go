package app

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3net"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// movedTill is a till whose adapter is still of v1: its settings are in the open and an invoice of it is under
// way. The host that moves it is the test, and so is the catalog.
type movedTill struct {
	*payWorld
	dir     string // where the panel and the host meet
	catalog v3trusttest.Release
	// fields are what the manifest of the catalog has otherwise.
	fields map[string]any
}

func newMovedTill(t *testing.T) *movedTill {
	t.Helper()
	data := t.TempDir()
	m := &movedTill{dir: filepath.Join(data, addonHostDir), catalog: v3trusttest.Catalog(time.Now()), fields: map[string]any{}}
	m.catalog.RevokedRefs, m.catalog.Edit = nil, m.edit
	m.catalog.Addons = []v3trusttest.Addon{{Ref: v3trusttest.YooKassa, IID: shopIID, Keys: []ed25519.PrivateKey{v3trusttest.Key("getmikan")},
		Versions: []v3trusttest.Version{{Version: "3.0.0"}}}}
	m.payWorld = emptyTill(t, []string{"webhook", "receipt_email"}, func(o *Options) {
		o.DataDir, o.AddonsV3Catalog = data, closedSite(v3index.Site{Origin: m.catalog.Origin()})
	})
	m.open()
	m.sell()
	m.exec(`INSERT INTO settings (key, value) VALUES ('addon.' || $1::TEXT, $2)`, shopIID, `{"enabled": true, "values": {"shop_id": "`+shopID+`", "secret_key": "`+shopKey+`"}}`)
	return m
}

// edit makes the manifest of the catalog that of the official adapter, but for its key and build.
func (m *movedTill) edit(kind, _ string, doc v3trusttest.Doc) {
	if kind != "manifest" {
		return
	}
	real := m.manifest()
	for _, field := range []string{"contributes", "secrets", "settings", "egress"} {
		doc[field] = real[field]
	}
	maps.Copy(doc, m.fields)
}

// invoice is one the adapter of v1 opened before the update, and the provider has.
func (m *movedTill) invoice(tg int64) db.Payment {
	m.t.Helper()
	const ext = "yk-before-the-update"
	provider := billing.AddonPrefix + shopIID
	m.exec(`INSERT INTO payments (provider, payload, external_id, tg_id, kind, tariff_id, tariff_name, amount, currency, status, created_at, term_days)
		VALUES ($1, 'under-way', $2, $3, 'new', $4, 'Month', 19900, 'RUB', 'pending', $5, 30)`, provider, ext, tg, m.plan.ID, time.Now().Unix())
	m.provider.invoices[ext] = providerInvoice{ID: ext, Status: "pending", Amount: 19900, Currency: "RUB"}
	pay, err := m.st.Q.GetPaymentByExternal(context.Background(), db.GetPaymentByExternalParams{Provider: provider, ExternalID: sql.NullString{String: ext, Valid: true}})
	if err != nil {
		m.t.Fatal(err)
	}
	return pay
}

// moves is the host giving the panel the plan of id, which brings the adapter over, and waits for the mark.
func (m *movedTill) moves(id string) v3migrate.StatusInstall {
	m.t.Helper()
	files := m.catalog.Files()
	sums := map[string]string{}
	for name, body := range files {
		sums[name] = secure.SHA256Hex(string(body))
		m.says(v3migrate.DocumentDir+"/"+sums[name], body)
	}
	doc := "addon." + strings.ReplaceAll(v3trusttest.YooKassa, "/", ".") + ".json"
	var listed struct {
		Versions []struct {
			Version, Digest string
			ManifestSHA256  string `json:"manifest_sha256"`
		}
	}
	if err := json.Unmarshal(files[doc], &listed); err != nil {
		m.t.Fatal(err)
	}
	v := listed.Versions[len(listed.Versions)-1]
	plan, err := json.Marshal(v3migrate.Plan{Format: 1, ID: strings.Repeat(id, 32), At: time.Now().UnixMilli(), Release: "3.0.0", FromRelease: "0.5.3.1",
		Basis: v3migrate.BasisUpdate, Ack: v3migrate.AckNone, Holder: v3migrate.HolderKeep, HostFeatures: slices.Sorted(maps.Keys(spec.HostFeatures)), Install: []v3migrate.PlanItem{}, Stop: []v3migrate.PlanStop{},
		Docs: &v3migrate.PlanDocs{Index: sums[v3trusttest.RootFile], IndexSig: sums[v3trusttest.RootFile+".sig"],
			Timestamp: sums[v3trusttest.TimestampFile], TimestampSig: sums[v3trusttest.TimestampFile+".sig"]},
		Adopt: []v3migrate.PlanItem{{IID: shopIID, Ref: v3trusttest.YooKassa, Version: v.Version, Digest: v.Digest, ManifestSHA256: v.ManifestSHA256, DocSHA256: sums[doc],
			From: &v3migrate.PlanFrom{Protocol: 1, Image: "ghcr.io/getmikan/adapter-yookassa", Version: "2.0.0"}}}})
	if err != nil {
		m.t.Fatal(err)
	}
	m.says(v3migrate.PlanFile, plan)
	var mark v3migrate.Status
	m.until("the mark of the plan", func() bool {
		b, err := os.ReadFile(filepath.Join(m.dir, filepath.FromSlash(v3migrate.StatusFile)))
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		if err != nil {
			m.t.Fatal(err)
		}
		return json.Unmarshal(b, &mark) == nil && mark.State == v3migrate.StateDone && mark.PlanID == strings.Repeat(id, 32)
	})
	return mark.Installs[shopIID]
}

// says is the host writing b into its file name.
func (m *movedTill) says(name string, b []byte) {
	m.t.Helper()
	path := filepath.Join(m.dir, filepath.FromSlash(name))
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), fsutil.WriteFileAtomic(path, b, 0o600)); err != nil {
		m.t.Fatal(err)
	}
}

// starts is the host running what the panel asks for.
func (m *movedTill) starts() {
	m.t.Helper()
	build, err := m.st.Q.GetAddonInstallRow(context.Background(), shopIID)
	if err != nil {
		m.t.Fatal(err)
	}
	v3net.Set(netip.MustParsePrefix(botWorldBridge.Subnet))
	m.t.Cleanup(func() { v3net.Set(netip.Prefix{}) })
	state, err := json.Marshal(map[string]any{"adapters": map[string]any{}, "host_features": []string{"addons-v3"}, "bridge": botWorldBridge,
		"installs": map[string]v3host.StateInstall{shopIID: {Runtime: v3host.RuntimeTypeContainer, Addr: shopPeer, Epoch: 1, Digest: build.Digest,
			ManifestSHA256: build.ManifestSha256.String, BootstrapSHA256: secure.SHA256Hex(shopBootstrap()), Status: v3host.StatusRunning}}})
	if err != nil {
		m.t.Fatal(err)
	}
	m.says(v3host.StateFile, state)
	m.until("the host's word on the adapter", func() bool {
		_, runs := m.p.AddonHost.Runtime(shopIID)
		return runs
	})
	m.letOut()
}

// A provider that calls while the adapter is not over to v3, for want of a plan or as it failed, is told to
// come again, not that there is no such address. What it says once the adapter is there is taken: the invoice
// of before the update is paid for with the key of before, which is nowhere in the open any more.
func TestAnInvoiceOutlivesTheMove(t *testing.T) {
	m := newMovedTill(t)
	pay := m.invoice(777)
	ext := pay.ExternalID.String
	comesAgain := func(when string) {
		t.Helper()
		if got := m.notify(ext, providerIP, nil); got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") == "" {
			t.Errorf("%s the provider is told %d, Retry-After %q", when, got.Code, got.Header().Get("Retry-After"))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); runAll(ctx, m.p.addonV3Workers...) }()
	m.stop = func() {
		m.p.closeAddonPolls()
		cancel()
		<-stopped
	}
	m.provider.paid(ext)
	comesAgain("before the plan")

	m.fields["secrets"] = map[string]any{}
	if got := m.moves("a"); got.Outcome != v3migrate.OutcomeFailed || got.Code != v3migrate.CodeSecretNotDeclared {
		t.Fatalf("by a version without the key the adapter is %+v", got)
	}
	comesAgain("after the move failed")

	delete(m.fields, "secrets")
	m.catalog.Seq++
	m.catalog.Addons[0].Versions = append(m.catalog.Addons[0].Versions, v3trusttest.Version{Version: "3.0.1"})
	if got := m.moves("b"); got.Outcome != v3migrate.OutcomeMoved {
		t.Fatalf("by a version with the key the adapter is %+v", got)
	}
	comesAgain("before the adapter runs")

	m.starts()
	a := m.newAdapter().start()
	if got := m.notify(ext, providerIP, nil); got.Code != http.StatusOK {
		t.Fatalf("the provider is told %d", got.Code)
	}
	m.sold(pay)
	if got := m.notifyAt(strings.Replace(m.webhookURL(), shopIID, "cardlink", 1), ext, providerIP, nil); got.Code != http.StatusNotFound {
		t.Errorf("an adapter nobody ever had: %d", got.Code)
	}
	m.wantNoKey(a)
	if n := m.count(`SELECT count(*) FROM settings WHERE position($1 IN value) > 0`, shopKey); n != 0 {
		t.Error("the key is in the settings still")
	}
}
