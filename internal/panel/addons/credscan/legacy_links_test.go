package credscan

import (
	"testing"

	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/settings"
)

// The secret and the tokens of panelimport's tests (tokens_test.go): Marzban's and
// PasarGuard's own code made the tokens with it.
const (
	legacySecret    = "s3cr3t-key-from-jwt-table"
	marzbanToken    = "aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAUGNuNGBJks"
	marzbanJWT      = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJpdmFuX3BldHJvdiIsImFjY2VzcyI6InN1YnNjcmlwdGlvbiIsImlhdCI6MTcwMDAwMDAwMH0.TZ3xx4BM_XaIEGDNJ__mG9s9DMuE29ZON8OwYqzyiqk"
	pasarGuardToken = "djMsNDIsMTc1OTQwMDAwMA.fa-02Knno9F0qsz39WtypLtudEubWHfKFrYoyF8skR4"
	pasarGuardHex   = "b2xnYSwxNzU5NDAwMDAw5ea3b3f821" // Marzban's format, signed in hex
)

// legacySecrets know the old panel the links came from, as its settings keep it.
func legacySecrets(t *testing.T, kind panelimport.Kind, secret string) PanelSecrets {
	t.Helper()
	return secrets(t, setting(settings.KeyLegacySubKind, string(kind)), setting(settings.KeyLegacySubSecret, secret))
}

// The links an old panel signed are served while its secret is set: a token the secret checks
// is a subscription's, alone, in its link or ending a sentence. The table keeps only the user
// such a token names, so the signature alone finds it.
func TestScanFindsTokensAnOldPanelSigned(t *testing.T) {
	marzban, pasarGuard := legacySecrets(t, panelimport.Marzban, legacySecret), legacySecrets(t, panelimport.PasarGuard, legacySecret)
	for _, c := range []struct {
		name  string
		s     PanelSecrets
		value string
	}{
		{"Marzban's token", marzban, marzbanToken},
		{"Marzban's link", marzban, "https://old.example.com/sub/" + marzbanToken + "/clash"},
		{"Marzban's JWT in its link", marzban, "https://old.example.com/sub/" + marzbanJWT},
		{"PasarGuard's token", pasarGuard, pasarGuardToken},
		{"PasarGuard's link ending a sentence", pasarGuard, "ссылка: https://old.example.com/sub/" + pasarGuardToken + "."},
		{"PasarGuard's token of Marzban's format", pasarGuard, "token=" + pasarGuardHex},
		{"a JWT whatever the panel", pasarGuard, marzbanJWT},
	} {
		wantKind(t, c.name, Scan(c.value, c.s), KindSubscriptionToken, c.value)
	}
	for _, c := range []struct {
		name  string
		s     PanelSecrets
		value string
	}{
		{"no secret known", PanelSecrets{}, marzbanToken},
		{"the kind alone", legacySecrets(t, panelimport.Marzban, ""), marzbanToken},
		{"another secret", legacySecrets(t, panelimport.Marzban, "another secret"), marzbanToken},
		{"another panel's format", marzban, pasarGuardToken},
		{"another id with 42's signature", pasarGuard, "djMsNDMsMTc1OTQwMDAwMA.fa-02Knno9F0qsz39WtypLtudEubWHfKFrYoyF8skR4"},
		{"a guessed signature", pasarGuard, "aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAAAAAAAAAAA"},
	} {
		if f := Scan(c.value, c.s); f != nil {
			t.Errorf("%s: finding %+v, want nothing", c.name, f)
		}
	}
}
