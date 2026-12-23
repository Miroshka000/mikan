package v3store

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// addAdapter makes the installation subs of the world the official payment adapter getmikan/pay
// from the catalog, and gives the manifests of a version of it that takes payments and of the next
// one that no longer does.
func (w *grantWorld) addAdapter() (pays, stops string) {
	w.t.Helper()
	const ref = "getmikan/pay"
	pays = storeManifest(w.t, w.st, []byte(fmt.Sprintf(`{"manifest": 3, "ref": %q, "version": "1.0.0", "contributes": {"payment":
		{"currencies": ["RUB"], "api_hosts": ["api.pay.example"], "checkout_hosts": ["pay.example"]}}}`, ref)), ref, "1.0.0", publisherFP)
	stops = addManifest(w.t, w.st, ref, "1.1.0")
	exec(w.t, w.st, `UPDATE addon_installs SET ref = $1, tier = 'official', source_kind = 'catalog', manifest_sha256 = $2, version = '1.0.0'`, ref, pays)
	return pays, stops
}

// takesPayments says whether the token of the build that runs is of a payment adapter.
func (w *grantWorld) takesPayments(s v3auth.Session) bool {
	w.t.Helper()
	p, err := w.authenticate(s.Token)
	if err != nil {
		w.t.Fatal(err)
	}
	if p.PaymentProvider != s.Principal.PaymentProvider {
		w.t.Errorf("the session says %t, its token %t", s.Principal.PaymentProvider, p.PaymentProvider)
	}
	return p.PaymentProvider
}

// Whether an installation takes payments is what the manifest of the build in force contributes,
// read as the build is approved, whatever the approval says of it and whatever the admin changes of
// the scopes after. The update takes over with its own at its handshake.
func TestPaymentAdapterIsTheBuildInForces(t *testing.T) {
	w := newGrantWorld(t)
	pays, stops := w.addAdapter()
	approve := func(slot v3auth.GrantSlot, digest, manifest string, said bool) {
		t.Helper()
		w.approveGrant(slot, v3auth.GrantRecord{Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64),
			Permissions: readAll(), PaymentProvider: said})
	}
	if w.takesPayments(w.session(1)) {
		t.Fatal("a build without contributes.payment takes payments")
	}
	approve(v3auth.SlotCurrent, worldBuild, pays, false)
	if !w.takesPayments(w.session(1)) {
		t.Fatal("the adapter takes no payments")
	}
	inst, err := NewInstalls(w.st.Q, w.host).InstallByIID(context.Background(), worldIID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.change(false, inst.Grant.Rev, addonauth.Grant{}); err != nil {
		t.Fatal(err)
	}
	if !w.takesPayments(w.session(1)) {
		t.Error("the admin took a scope away, and with it the payments")
	}
	approve(v3auth.SlotNext, "sha256:next", stops, true)
	if !w.takesPayments(w.session(1)) {
		t.Error("an update that has not started took the payments from the build in force")
	}
	w.run(2, "sha256:next")
	if w.takesPayments(w.session(2)) {
		t.Error("the update has no contributes.payment and takes payments")
	}
}
