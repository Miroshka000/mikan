package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/config"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/release"
)

// panelVersion is the panel's release the tests run as.
const panelVersion = "0.5.2.1-rc.17"

// The host script opens the new inbound's port in ufw from stdout, so it must be bare.
func TestInboundAddPrintsPortForHostScript(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := inboundCmd(ctx, st, config.Config{}, []string{"add", "anytls"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "2083/tcp\n" {
		t.Fatalf("stdout must be port/network, got %q", out.String())
	}
	if err := inboundCmd(ctx, st, config.Config{}, []string{"add", "anytls", "--port", "2083"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "anytls") {
		t.Fatalf("a taken port named by the admin must name the owner: %v", err)
	}
	// With no port named, the second one takes a free port of the pool, and the host
	// script opens that one.
	out.Reset()
	if err := inboundCmd(ctx, st, config.Config{}, []string{"add", "anytls"}, &out, &errOut); err != nil || out.String() == "2083/tcp\n" || !strings.HasSuffix(out.String(), "/tcp\n") {
		t.Fatalf("the second anytls: %v %q", err, out.String())
	}
	out.Reset()
	if err := inboundCmd(ctx, st, config.Config{}, []string{"list"}, &out, &errOut); err != nil || !strings.Contains(out.String(), "2083/tcp") {
		t.Fatalf("list: %v %q", err, out.String())
	}
}

// A moved inbound's port goes to stdout for ufw on this server only; a remote node's port
// is opened on that node's server, so the panel's host script must not open it here.
func TestInboundSetPrintsPortOnlyForOwnNode(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	if err := domain.Seed(ctx, st, now); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := inboundCmd(ctx, st, config.Config{}, []string{"set", "vless-xhttp", "--port", "2443"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "2443/tcp\n" || !strings.Contains(errOut.String(), "443 → 2443/tcp") {
		t.Fatalf("own node: stdout %q, stderr %q", out.String(), errOut.String())
	}

	n, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "🇺🇸 США", Address: "203.0.113.7:25305", PublicHost: "203.0.113.7", CreatedAt: now.Unix(), UpdatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	node := strconv.FormatInt(n.ID, 10)
	for _, args := range [][]string{
		{"add", "hysteria2", "--node", node, "--port", "2443"},
		{"set", "hysteria2", "--node", node, "--port", "3443"},
	} {
		out.Reset()
		errOut.Reset()
		if err := inboundCmd(ctx, st, config.Config{}, args, &out, &errOut); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), "ufw allow "+args[len(args)-1]+"/udp") {
			t.Fatalf("%v: remote node must not print a rule for this server: stdout %q, stderr %q", args, out.String(), errOut.String())
		}
	}
	if err := inboundCmd(ctx, st, config.Config{}, []string{"set", "nope", "--port", "3000"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown inbound: %v", err)
	}
}

// A port the admin asks for is refused with what holds it, whatever the kind: a kind added to
// the panel says what it is here too, not that some nameless inbound holds the port.
func TestEveryPortKindHasAText(t *testing.T) {
	for _, k := range domain.PortKinds() {
		if portTexts[k] == "" {
			t.Errorf("no text for a port held by %q", k)
		}
	}
	if got := portHolder(domain.PortHolder{Kind: domain.PortInbound, Name: "vless-xhttp"}); got != "the port is taken by inbound vless-xhttp" {
		t.Fatalf("another inbound: %q", got)
	}
}

// The host `mikan` script of every installed version waits for the panel after an update
// with path=$(admin url | sed -E 's#https?://[^/]+/##'); 0.1.2 broke it by printing
// "Адрес: ..." and the login on stdout, and every update rolled back.
func TestURLStdoutParsesInHostScript(t *testing.T) {
	var out, errOut bytes.Buffer
	printURL(&out, &errOut, "https://vpn.example.com:21355/Abc123secret/", "k7x2m9qfa4tw")
	if out.String() != "https://vpn.example.com:21355/Abc123secret/\n" {
		t.Fatalf("stdout must be the bare link, got %q", out.String())
	}
	path := regexp.MustCompile(`https?://[^/]+/`).ReplaceAllString(strings.TrimSpace(out.String()), "")
	if path != "Abc123secret/" {
		t.Fatalf("host script would request %q", path)
	}
	if !strings.Contains(errOut.String(), "k7x2m9qfa4tw") {
		t.Fatalf("the login still shows in the terminal: %q", errOut.String())
	}
}

// The installer bootstraps the panel in the language picked first; the panel then opens
// in it and names its defaults in it.
func TestBootstrapStoresDefaultLang(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	args := []string{"--public-host", "203.0.113.10", "--port", "21355", "--password-stdin"}
	pw := strings.NewReader("correct-horse-battery\n")
	var out bytes.Buffer
	if err := bootstrap(ctx, st, set, config.Config{}, append(args, "--lang", "de"), pw, &out); err == nil || !strings.Contains(err.Error(), "--lang") {
		t.Fatalf("an unknown language: %v", err)
	}
	if err := bootstrap(ctx, st, set, config.Config{}, append(args, "--lang", "en"), pw, &out); err != nil {
		t.Fatal(err)
	}
	if lang, err := set.Lang(ctx); err != nil || lang != "en" {
		t.Fatalf("default language %q %v", lang, err)
	}
	if !strings.Contains(out.String(), "https://203.0.113.10:21355/") || strings.Contains(out.String(), "correct-horse-battery") {
		t.Fatalf("output: %q", out.String())
	}
}

// --node-mode is the mode of new nodes and of the panel's own node. A panel installed alone
// takes it for new nodes and the first-run wizard alone: an own node the database has all
// the same (a backup's) is no node of this panel's to set up.
func TestBootstrapNodeModeWithoutLocalNode(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name      string
		cfg       config.Config
		dropLocal bool
		ownMode   string
	}{
		{"panel and node", config.Config{}, false, domain.NodeModeManual},
		{"panel alone", config.Config{LocalNodeOff: true}, true, ""},
		{"panel alone, a backup's own node", config.Config{LocalNodeOff: true}, false, domain.NodeModeAuto},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, err := storetest.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if c.dropLocal {
				if _, err := st.DB.ExecContext(ctx, "DELETE FROM nodes WHERE id = $1", store.LocalNode); err != nil {
					t.Fatal(err)
				}
			}
			set := settings.New(st.Q)
			args := []string{"--public-host", "203.0.113.10", "--port", "21355", "--node-mode", "manual", "--password-stdin"}
			if err := bootstrap(ctx, st, set, c.cfg, args, strings.NewReader("correct-horse-battery\n"), io.Discard); err != nil {
				t.Fatal(err)
			}
			mode, _, err := settings.Get[string](ctx, set, settings.KeyDefaultNodeMode)
			wizard, _, werr := settings.Get[bool](ctx, set, settings.KeyModeWizardDone)
			if err != nil || werr != nil || mode != domain.NodeModeManual || !wizard {
				t.Errorf("new nodes %q, wizard done %v (%v %v)", mode, wizard, err, werr)
			}
			own, err := st.Q.GetNode(ctx, store.LocalNode)
			if c.ownMode == "" {
				if err == nil {
					t.Error("the own node was made")
				}
				return
			}
			if err != nil || own.Mode != c.ownMode {
				t.Errorf("own node in %q, want %q (%v)", own.Mode, c.ownMode, err)
			}
		})
	}
}

// The shell takes the same hosts as the admin panel (internal/hostname): bootstrap, node
// add and node set alike.
func TestHostsAreChecked(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	var out, errOut bytes.Buffer
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--public-host", "vpn example.com", "--port", "21355"}, "--public-host"},
		{[]string{"--public-host", "203.0.113.10", "--port", "21355", "--domain", "-vpn.example.com"}, "--domain"},
	} {
		if err := bootstrap(ctx, st, set, config.Config{}, append(c.args, "--password-stdin"), strings.NewReader("correct-horse-battery\n"), &out); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("bootstrap %v: %v", c.args, err)
		}
	}
	// The shell asks public DNS where a node's domain leads, as the panel does.
	records := map[string]string{"b.example.com": "198.51.100.20", "other.example.com": "198.51.100.7"}
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ans := map[string]any{"Status": 3, "Answer": []any{}}
		if ip, ok := records[r.URL.Query().Get("name")]; ok {
			ans["Status"] = 0
			if r.URL.Query().Get("type") == "A" {
				ans["Answer"] = []any{map[string]any{"type": 1, "data": ip}}
			}
		}
		_ = json.NewEncoder(w).Encode(ans)
	}))
	defer doh.Close()
	prev := nodeDNS
	nodeDNS = &dnscheck.Checker{Resolvers: []string{doh.URL}, HTTP: http.DefaultClient}
	defer func() { nodeDNS = prev }()
	data := t.TempDir()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "--name", "B", "--host", "198.51.100.20/24"}, "--host"},
		{[]string{"add", "--name", "B", "--host", "198.51.100.20", "--domain", "b"}, "--domain"},
		{[]string{"add", "--name", "C", "--host", "198.51.100.30", "--domain", "other.example.com"}, "does not lead to the node"},
		{[]string{"add", "--name", "proxy", "--host", "198.51.100.30"}, "--name: this is the name of a group"},
	} {
		if err := nodeCmd(ctx, st, data, panelVersion, c.args, &out, &errOut); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("node %v: %v", c.args, err)
		}
	}
	out.Reset()
	errOut.Reset()
	if err := nodeCmd(ctx, st, data, panelVersion, []string{"add", "--name", "B", "--host", "198.51.100.20", "--api-port", "40000", "--domain", "b.example.com"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	// The node's install command is the panel's release, and the key is not in it: the
	// installer asks for it.
	if key := strings.TrimSpace(out.String()); key == "" || !strings.Contains(errOut.String(), release.NodeJoinCommand(panelVersion)) || strings.Contains(errOut.String(), key) {
		t.Errorf("node add said %q", errOut.String())
	}
	// A name is one node's: the panel compares them without regard to case.
	if err := nodeCmd(ctx, st, data, panelVersion, []string{"add", "--name", "b", "--host", "198.51.100.30"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "--name: another node has this name") {
		t.Errorf("a second B: %v", err)
	}
	nodes, err := st.Q.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := nodes[len(nodes)-1]
	id := strconv.FormatInt(b.ID, 10)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"set", id, "--host", "b..example.com"}, "--host"},
		{[]string{"set", id, "--domain", "b.example.123"}, "--domain"},
		{[]string{"set", id, "--domain", "other.example.com"}, "does not lead to the node (198.51.100.7 → 198.51.100.20)"},
		{[]string{"set", id, "--domain", "nowhere.example.com"}, "no A or AAAA record"},
		{[]string{"set", id, "--name", "PROXY"}, "--name: this is the name of a group"},
		{[]string{"set", id, "--host", "198.51.100.99"}, "does not lead to the node"},
	} {
		if err := nodeCmd(ctx, st, data, panelVersion, c.args, &out, &errOut); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("node %v: %v", c.args, err)
		}
	}
	if err := nodeCmd(ctx, st, data, panelVersion, []string{"set", id, "--host", " 198.51.100.21 ", "--domain", ""}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Q.GetNode(ctx, b.ID); err != nil || n.PublicHost != "198.51.100.21" || n.Address != "198.51.100.21:40000" {
		t.Fatalf("moved: %+v %v", n, err)
	}
}

// The backup holds secrets: it is never readable by others, not even for a moment.
func TestBackupIsPrivateAndConsistent(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.db")
	dsn := schemaDSN(t, st)
	if err := databaseBackup(ctx, dsn, path); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup file: %v %v", fi, err)
	}
	// An existing backup is not overwritten, and is left as it was.
	before, _ := os.ReadFile(path)
	if err := databaseBackup(ctx, dsn, path); err == nil {
		t.Fatal("a second backup over the first")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("the existing backup was changed")
	}
	// A bad path leaves nothing behind.
	if err := databaseBackup(ctx, dsn, filepath.Join(t.TempDir(), "no", "dir", "x.db")); err == nil {
		t.Fatal("a path that cannot be written")
	}
}

// The health check takes any answer of the panel but a server error: the root is a 404, or
// the admin's own site with its 200, and a panel with a site was called unhealthy.
func TestHealthProbeTakesTheOwnSite(t *testing.T) {
	for status, ok := range map[int]bool{http.StatusNotFound: true, http.StatusOK: true, http.StatusBadGateway: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		err := probe(srv.Client(), srv.URL+"/")
		srv.Close()
		if (err == nil) != ok {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

// node list says where each node's API is and where its clients connect, the panel's own
// node as local; node key gives a remote node a new join key, which says hello to the
// panel's address; node set saves what its flags change. A refusal says what is wrong.
func TestNodeListKeyAndSet(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	prev := nodeDNS
	nodeDNS = nil // the domains of this test lead nowhere: no DNS asked
	defer func() { nodeDNS = prev }()
	set := settings.New(st.Q)
	if err := settings.Set(ctx, set, settings.KeyPublicHost, "203.0.113.10"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, set, settings.KeyPanelPort, 21355); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	run := func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := nodeCmd(ctx, st, data, panelVersion, args, &out, &errOut)
		return out.String(), errOut.String(), err
	}
	if _, _, err := run("add", "--name", "B", "--host", "198.51.100.20", "--api-port", "40000", "--domain", "b.example.com"); err != nil {
		t.Fatal(err)
	}
	nodes, err := st.Q.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := nodes[len(nodes)-1]
	id := strconv.FormatInt(b.ID, 10)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "node needs list, add, key or set"},
		{[]string{"move"}, `unknown node subcommand "move"`},
		{[]string{"add", "--name", " ", "--host", "198.51.100.30"}, "--name and --host are required"},
		{[]string{"add", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"key"}, "name the node by its ID: mikan admin node list"},
		{[]string{"key", "0"}, `bad node ID "0"`},
		{[]string{"key", "99"}, "no node 99"},
		{[]string{"key", "1"}, "the panel's own node needs no key"},
		{[]string{"set"}, "name the node by its ID: mikan admin node list"},
		{[]string{"set", "99", "--name", "C"}, "no node 99"},
		{[]string{"set", id, "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"set", id, "--mode", "fast"}, "--mode: want auto, manual or expert"},
	} {
		if _, _, err := run(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("node %v: %v", c.args, err)
		}
	}

	key, said, err := run("key", id)
	if err != nil {
		t.Fatal(err)
	}
	k, err := nodetls.DecodeKey(key)
	if err != nil || k.PanelURL != "https://203.0.113.10:21355" || k.Host != "b.example.com" || strings.Count(key, "\n") != 1 || said != "The node's old key no longer works.\n" {
		t.Fatalf("node key: %q %+v %v, said %q", key, k, err, said)
	}
	if n, err := st.Q.GetNode(ctx, b.ID); err != nil || n.CertSha256 == b.CertSha256 {
		t.Fatalf("the node's old key still works: %v", err)
	}
	if rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 1}); err != nil || len(rows) != 1 || rows[0].Action != "cli.node_rekey" || rows[0].TargetID.String != id {
		t.Fatalf("activity log: %+v %v", rows, err)
	}
	// A panel whose address cannot be read gives a key without it: the node waits for the
	// panel then.
	if err := st.Q.SetSetting(ctx, db.SetSettingParams{Key: settings.KeyPanelPort, Value: `"x"`}); err != nil {
		t.Fatal(err)
	}
	key, _, err = run("key", id)
	if k, kerr := nodetls.DecodeKey(key); err != nil || kerr != nil || k.PanelURL != "" {
		t.Fatalf("a key without the panel's address: %+v %v %v", k, err, kerr)
	}
	if err := settings.Set(ctx, set, settings.KeyPanelPort, 21355); err != nil {
		t.Fatal(err)
	}

	if out, said, err := run("set", id, "--enabled=false", "--mode", "manual"); err != nil || out != "" || said != "Node "+id+" \"B\" saved. The panel applies the changes within 30 seconds.\n" {
		t.Fatalf("node set: %v, said %q %q", err, out, said)
	}
	if n, err := st.Q.GetNode(ctx, b.ID); err != nil || n.Enabled != 0 || n.Mode != domain.NodeModeManual || n.Name != "B" || n.Domain != "b.example.com" {
		t.Fatalf("node set saved %+v %v", n, err)
	}
	out, said, err := run("list")
	want := "ID  NAME  MODE    API ADDRESS          CLIENTS CONNECT TO   ENABLED\n" +
		"1         auto    local                the panel's address  yes\n" +
		id + "   B     manual  198.51.100.20:40000  b.example.com        no\n"
	if err != nil || out != want || said != "" {
		t.Fatalf("node list: %v\n%s\nwant\n%s", err, out, want)
	}

	// The panel's certificate for its nodes comes first: without it no node is added and no
	// key changes.
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := st.Q.GetNode(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "--name", "C", "--host", "198.51.100.30"}, {"key", id}} {
		var out, errOut bytes.Buffer
		if err := nodeCmd(ctx, st, notDir, panelVersion, args, &out, &errOut); err == nil || out.Len() != 0 || errOut.Len() != 0 {
			t.Errorf("node %v without the panel's certificate: %v, said %q %q", args, err, out.String(), errOut.String())
		}
	}
	if n, err := st.Q.GetNode(ctx, b.ID); err != nil || n.CertSha256 != before.CertSha256 {
		t.Fatalf("the key changed without the panel's certificate: %v", err)
	}

	// What the database refuses is passed on as it is.
	faulty, err := storetest.WithFault(ctx, st, func(query string) error {
		if strings.HasPrefix(query, "-- name: ListNodes ") || strings.HasPrefix(query, "-- name: SetNodeCert ") {
			return errors.New("disk full")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	for _, args := range [][]string{{"list"}, {"key", id}} {
		var out, errOut bytes.Buffer
		if err := nodeCmd(ctx, faulty, data, panelVersion, args, &out, &errOut); err == nil || !strings.Contains(err.Error(), "disk full") || out.Len() != 0 {
			t.Errorf("node %v on a failing database: %v, stdout %q", args, err, out.String())
		}
	}

	// The rules a node is checked against are read before anything is written.
	if err := st.Q.SetSetting(ctx, db.SetSettingParams{Key: settings.KeyGroupMain, Value: "{"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "--name", "C", "--host", "198.51.100.30"}, {"set", id, "--name", "C"}} {
		if _, _, err := run(args...); err == nil || !strings.Contains(err.Error(), "setting "+settings.KeyGroupMain) {
			t.Errorf("node %v without its rules: %v", args, err)
		}
	}
	if after, err := st.Q.ListNodes(ctx); err != nil || len(after) != len(nodes) || after[len(after)-1].Name != "B" {
		t.Fatalf("nodes after the refusals: %+v %v", after, err)
	}
}

// admin url prints the panel's link alone on stdout and the login on stderr, reset-path
// gives the panel a new link, and disable-2fa turns an admin's 2FA off. adminCmd runs each
// on the store the environment names, as on the server, and refuses a panel not set up.
func TestAdminURLResetPathAndDisable2FA(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := storetest.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	t.Setenv("MIKAN_DATABASE_URL", schemaDSN(t, st))
	t.Setenv("MIKAN_DATA_DIR", dir)
	notSetUp := "the panel is not set up: run `mikan admin bootstrap`"
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "admin needs a subcommand"},
		{[]string{"nope"}, `unknown admin subcommand "nope"`},
		{[]string{"url"}, notSetUp},
		{[]string{"reset-path"}, notSetUp},
		{[]string{"disable-2fa"}, "no admins: the panel is not set up"},
		{[]string{"disable-2fa", "--bogus"}, "flag provided but not defined: -bogus"},
	} {
		if err := adminCmd(ctx, c.args, panelVersion); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("admin %v: %v", c.args, err)
		}
	}
	// A panel not set up is refused before anything is written: reset-path saves no link,
	// bootstrap makes the first one, and the activity log stays empty.
	set := settings.New(st.Q)
	if path, err := set.String(ctx, settings.KeyAdminPath); err != nil || path != "" {
		t.Fatalf("reset-path saved a link on a panel not set up: %q %v", path, err)
	}
	if rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 1}); err != nil || len(rows) != 0 {
		t.Fatalf("the activity log of a panel not set up: %+v %v", rows, err)
	}

	last := func() db.AuditLog {
		t.Helper()
		rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
		if err != nil || len(rows) != 1 {
			t.Fatalf("activity log: %+v %v", rows, err)
		}
		return rows[0]
	}
	run := func(cmd func(context.Context, *store.Store, *settings.Settings, io.Writer, io.Writer) error) (string, string, error) {
		var out, errOut bytes.Buffer
		err := cmd(ctx, st, set, &out, &errOut)
		return out.String(), errOut.String(), err
	}
	disable := func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := disable2FA(ctx, st, args, &out, &errOut)
		return out.String(), errOut.String(), err
	}
	args := []string{"--public-host", "203.0.113.10", "--port", "21355", "--username", "owner", "--admin-path", "OldSecretPath123", "--password-stdin"}
	if err := bootstrap(ctx, st, set, config.Config{}, args, strings.NewReader("correct-horse-battery\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := run(urlCmd); err != nil || out != "https://203.0.113.10:21355/OldSecretPath123/\n" || errOut != "Login: owner\n" {
		t.Fatalf("url: %v, stdout %q, stderr %q", err, out, errOut)
	}
	out, errOut, err := run(resetPath)
	path, perr := set.String(ctx, settings.KeyAdminPath)
	if err != nil || perr != nil || path == "OldSecretPath123" || errOut != "" ||
		out != "New link (the old one stops working within 5 seconds):\nhttps://203.0.113.10:21355/"+path+"/\n" {
		t.Fatalf("reset-path: %v %v, stdout %q, stderr %q", err, perr, out, errOut)
	}
	if e := last(); e.Action != "cli.reset_path" || e.TargetID.Valid {
		t.Fatalf("activity log: %+v", e)
	}

	a, err := st.Q.GetAdminByUsername(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Q.SetAdminTOTP(ctx, db.SetAdminTOTPParams{TotpSecret: sql.NullString{String: "JBSWY3DPEHPK3PXP", Valid: true}, ID: a.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := disable("--username", "nobody"); err == nil || err.Error() != `no admin "nobody"` {
		t.Fatalf("an unknown admin: %v", err)
	}
	if out, errOut, err := disable("--username", "Owner"); err != nil || out != "2FA is off for owner.\n" || errOut != "" {
		t.Fatalf("disable-2fa: %v, stdout %q, stderr %q", err, out, errOut)
	}
	if a, err := st.Q.GetAdmin(ctx, a.ID); err != nil || a.TotpSecret.Valid {
		t.Fatalf("2FA stays on: %+v %v", a, err)
	}
	if e := last(); e.Action != "cli.disable_2fa" || e.TargetType.String != "admin" || e.TargetID.String != "owner" {
		t.Fatalf("activity log: %+v", e)
	}

	// With several admins the link goes without a login, and disable-2fa wants a name.
	if _, err := st.Q.CreateAdmin(ctx, db.CreateAdminParams{Username: "second", PasswordHash: a.PasswordHash, CreatedAt: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := run(urlCmd); err != nil || out != "https://203.0.113.10:21355/"+path+"/\n" || errOut != "" {
		t.Fatalf("url with two admins: %v, stdout %q, stderr %q", err, out, errOut)
	}
	if _, _, err := disable(); err == nil || err.Error() != "there are several admins: pass --username" {
		t.Fatalf("disable-2fa with two admins: %v", err)
	}
}

// disable-2fa ends the admin's developer mode of addons in its transaction and suspends the grants
// approved in it (addons v3, §2.8), another admin's mode aside, and says so; the line of the
// journal is the console's.
func TestDisable2FAEndsTheDevMode(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().Unix()
	for _, q := range []string{
		`INSERT INTO admins (id, username, password_hash, totp_secret, created_at) VALUES (1, 'owner', 'x', 'secret', 1), (2, 'second', 'x', 'secret', 1)`,
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/a', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT iid, 'local/' || iid, 'local', 3, '1.0.0', 'sha256:b', sha256, 'local', 'running', 1, 1 FROM addon_manifests, (VALUES ('a'), ('b')) AS i(iid)`,
		fmt.Sprintf(`INSERT INTO addon_dev_mode (admin_id, enabled_at, until) VALUES (1, %d, %d), (2, %d, %d)`, now, now+3600, now, now+3600),
		fmt.Sprintf(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_by, approved_at, dev_until)
			SELECT iid, 'current', 1, 'active', 'sha256:b', sha256, repeat('c', 64), by, 1, %d FROM addon_manifests, (VALUES ('a', 1), ('b', 2)) AS g(iid, by)`, now+3600),
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var out, errOut bytes.Buffer
	if err := disable2FA(ctx, st, []string{"--username", "owner"}, &out, &errOut); err != nil || errOut.String() != "" {
		t.Fatalf("disable-2fa: %v, stderr %q", err, errOut.String())
	}
	if want := "2FA is off for owner.\nThe developer mode of addons ended with it, and the rights approved in it are suspended: a.\n"; out.String() != want {
		t.Fatalf("stdout %q, want %q", out.String(), want)
	}
	var modes, suspended string
	if err := st.DB.QueryRowContext(ctx, `SELECT (SELECT string_agg(admin_id::text, ',') FROM addon_dev_mode),
		(SELECT string_agg(iid || ' ' || suspend_reason, ',') FROM addon_grants_v3 WHERE state = 'suspended')`).Scan(&modes, &suspended); err != nil {
		t.Fatal(err)
	}
	if modes != "2" || suspended != "a dev_mode" {
		t.Fatalf("modes of admins %q, suspended %q", modes, suspended)
	}
	rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: math.MaxInt64, Lim: 10})
	if err != nil || len(rows) != 2 || rows[0].Action != "cli.disable_2fa" || rows[1].Action != "addon.dev_mode_off" || rows[1].AdminID.Valid ||
		!strings.Contains(rows[1].Details.String, `"totp_off":true`) {
		t.Fatalf("activity log %+v, %v", rows, err)
	}
}
