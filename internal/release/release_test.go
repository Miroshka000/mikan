package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// The command to install a node holds no key: the installer asks for it. A release panel's
// is its own release's installer (the latest stable one may predate a beta's --join without
// a key); a development build's is the latest release's. testdata/join-commands.json is
// run by the installer's tests too (join_command in installer/src/release.rs), so the
// panel and the installer give the same text for the same version.
func TestNodeJoinCommand(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/join-commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Commands []struct {
			Version string `json:"version"`
			Command string `json:"command"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Commands) == 0 {
		t.Fatal("testdata/join-commands.json has no commands")
	}
	for _, c := range table.Commands {
		if got := NodeJoinCommand(c.Version); got != c.Command {
			t.Errorf("NodeJoinCommand(%q) = %q, the table says %q", c.Version, got, c.Command)
		}
	}
}

func TestSubCommand(t *testing.T) {
	got := SubCommand("v0.5.2.1-rc.13", "https://[2001:db8::1]:8443", "subscriptions")
	want := "curl -fsSL https://github.com/" + Repo + "/releases/download/v0.5.2.1-rc.13/install.sh | sudo bash -s -- --sub" +
		" --release '0.5.2.1-rc.13' --upstream 'https://[2001:db8::1]:8443' --path 'subscriptions'"
	if got != want {
		t.Fatalf("SubCommand = %q, want %q", got, want)
	}
	if got := SubCommand("dev", "https://panel.example", "subscriptions"); got != "" {
		t.Fatalf("SubCommand for a development build = %q", got)
	}
}

func manifest(t *testing.T) []byte {
	t.Helper()
	data, err := json.Marshal(Manifest{
		Version: "0.3.9", Published: time.Unix(1_800_000_000, 0).UTC(),
		Image: "ghcr.io/miroshka000/mikan", Digest: "sha256:" + strings.Repeat("ab", 32),
		Installer: map[string]Asset{"x86_64": {URL: "https://example.com/mikan-x86_64", SHA256: strings.Repeat("cd", 32)}},
		Notes:     map[string]string{"en": "- faster", "ru": "- быстрее"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParse(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := manifest(t)
	sig := Sign(data, priv)

	m, err := Parse(data, sig, pub)
	if err != nil {
		t.Fatal(err)
	}
	if m.Ref() != "ghcr.io/miroshka000/mikan@sha256:"+strings.Repeat("ab", 32) || m.Notes["ru"] != "- быстрее" {
		t.Fatalf("manifest: %+v", m)
	}

	tampered := []byte(strings.Replace(string(data), "0.3.9", "0.4.0", 1))
	if _, err := Parse(tampered, sig, pub); !errors.Is(err, ErrSignature) {
		t.Fatalf("a changed manifest is refused: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Parse(data, sig, other); !errors.Is(err, ErrSignature) {
		t.Fatalf("another key's signature is refused: %v", err)
	}
	if _, err := Parse(data, "not base64!", pub); !errors.Is(err, ErrSignature) {
		t.Fatalf("garbage signature: %v", err)
	}

	// Signed, but pointing somewhere else than GitHub Packages.
	bad := []byte(strings.Replace(string(data), "ghcr.io/", "docker.io/", 1))
	if _, err := Parse(bad, Sign(bad, priv), pub); err == nil {
		t.Fatal("an image outside ghcr.io is refused")
	}
}

// A later release may add a field to the manifest; the panels out there must still read it.
func TestParseIgnoresUnknownFields(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte(strings.Replace(string(manifest(t)), `"version"`, `"channel":"beta","version"`, 1))
	m, err := Parse(data, Sign(data, priv), pub)
	if err != nil || m.Version != "0.3.9" {
		t.Fatalf("a manifest with a new field: %+v, %v", m, err)
	}
}

func TestEmbeddedKeys(t *testing.T) {
	for _, k := range append([]string{CatalogKey, CommunityKey}, ReleaseKeys...) {
		if _, err := Key(k); err != nil {
			t.Fatalf("the embedded key %s: %v", k, err)
		}
	}
	if len(TrustedKeys()) != len(ReleaseKeys) {
		t.Fatal("TrustedKeys is not ReleaseKeys")
	}
}

// Only the project's own namespace on GitHub Packages, and installers with a real
// checksum behind https, as the installer checks (installer/src/release.rs).
func TestParseImageAndInstallers(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	accept := func(data []byte) error {
		_, err := Parse(data, Sign(data, priv), pub)
		return err
	}
	good := string(manifest(t))
	if err := accept([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{
		"ghcr.io/miroshka000/mikan-node", "ghcr.io/miroshka000/tools/mikan_x.1",
	} {
		if err := accept([]byte(strings.Replace(good, "ghcr.io/miroshka000/mikan", image, 1))); err != nil {
			t.Errorf("%s: %v", image, err)
		}
	}
	for _, image := range []string{
		"docker.io/miroshka000/mikan", "ghcr.io/someone-else/mikan", "ghcr.io/Miroshka000/mikan", "ghcr.io/miroshka000/",
		"ghcr.io/miroshka000/../x", "ghcr.io/miroshka000/Mikan", "ghcr.io/miroshka000/mi kan", "ghcr.io/miroshka000/m$x",
		`ghcr.io/miroshka000/m\nx`, "ghcr.io/miroshka0001/mikan", "ghcr.io/mikan",
	} {
		if accept([]byte(strings.Replace(good, "ghcr.io/miroshka000/mikan", image, 1))) == nil {
			t.Errorf("image %q accepted", image)
		}
	}
	for name, bad := range map[string]string{
		"short hash":     strings.Replace(good, strings.Repeat("cd", 32), "cdcd", 1),
		"uppercase hash": strings.Replace(good, strings.Repeat("cd", 32), strings.Repeat("CD", 32), 1),
		"not hex":        strings.Replace(good, strings.Repeat("cd", 32), strings.Repeat("zz", 32), 1),
		"plain http":     strings.Replace(good, "https://example.com", "http://example.com", 1),
		"no url":         strings.Replace(good, "https://example.com/mikan-x86_64", "", 1),
	} {
		if accept([]byte(bad)) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// testdata/versions.json is read by the installer's tests as well (installer/src/release.rs):
// both sides order and refuse versions the same way.
func TestVersionTable(t *testing.T) {
	data, err := os.ReadFile("../../testdata/versions.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Pairs []struct {
			A, B  string
			Newer bool
		}
		Valid, Invalid []string
		FirstV3        string `json:"first_v3"`
		V3             []string
		BeforeV3       []string `json:"before_v3"`
	}
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Pairs) == 0 || len(table.Valid) == 0 || len(table.Invalid) == 0 || len(table.V3) == 0 || len(table.BeforeV3) == 0 {
		t.Fatal("empty version table")
	}
	for _, c := range table.Pairs {
		if got := Newer(c.A, c.B); got != c.Newer {
			t.Errorf("Newer(%q, %q) = %v", c.A, c.B, got)
		}
		if c.Newer && Newer(c.B, c.A) {
			t.Errorf("Newer(%q, %q) and the other way round", c.A, c.B)
		}
	}
	for _, v := range table.Valid {
		if versionParts(v) == nil {
			t.Errorf("%q refused", v)
		}
	}
	for _, v := range table.Invalid {
		if versionParts(v) != nil {
			t.Errorf("%q accepted", v)
		}
	}
	if FirstV3 != table.FirstV3 {
		t.Errorf("FirstV3 is %q, the table has %q", FirstV3, table.FirstV3)
	}
	for v3, versions := range map[bool][]string{true: table.V3, false: table.BeforeV3} {
		for _, v := range versions {
			if IsV3(v) != v3 {
				t.Errorf("IsV3(%q) = %v", v, !v3)
			}
		}
	}
}

func TestFourComponentManifest(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, version := range []string{"0.5.0.0", "0.5.0.1", "0.5.0.10-rc.1"} {
		data := []byte(strings.Replace(string(manifest(t)), "0.3.9", version, 1))
		if _, err := Parse(data, Sign(data, priv), pub); err != nil {
			t.Fatalf("version %s: %v", version, err)
		}
	}
	data := []byte(strings.Replace(string(manifest(t)), "0.3.9", "0.5.0.1.2", 1))
	if _, err := Parse(data, Sign(data, priv), pub); err == nil {
		t.Fatal("five components are refused")
	}
}

// Valid is what a request for a release may name: a version, nothing else of any length.
func TestValidAndAtLeast(t *testing.T) {
	for _, v := range []string{"0.5.0.2", "0.5.0", "1.2.3", "0.5.0.2-rc.1", "0.5.0.10"} {
		if !Valid(v) {
			t.Errorf("%q refused", v)
		}
	}
	for _, v := range []string{"", "dev", "latest", "v0.5.0.2", "0.5", "0.5.0.2.1", " 0.5.0.2", "0.5.0.2\n", "../0.5.0.2", "0.5.0.2-", "0.5.0.2-" + strings.Repeat("x", 80)} {
		if Valid(v) {
			t.Errorf("%q accepted", v)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.5.0.2", "0.5.0.2", true}, {"0.5.0.3", "0.5.0.2", true}, {"0.5.1.0", "0.5.0.2", true}, {"0.6.0", "0.5.0.2", true},
		{"0.5.0.1", "0.5.0.2", false}, {"0.5.0", "0.5.0.2", false}, {"0.5.0.2-rc.1", "0.5.0.2", false}, {"0.5.0.0", "0.5.0", true},
		{"dev", "0.5.0.2", false}, {"0.5.0.2", "dev", false}, {"", "", false},
	} {
		if got := AtLeast(c.a, c.b); got != c.want {
			t.Errorf("AtLeast(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestNotes(t *testing.T) {
	log := []byte("# Changelog\n\n## 0.3.10\n### en\n- later\n\n## 0.3.9\n### en\n- one\n- two\n\n### ru\n- раз\n- два\n\n## 0.3.8\n### en\n- old\n")
	n := Notes(log, "0.3.9")
	if n["en"] != "- one\n- two" || n["ru"] != "- раз\n- два" || len(n) != 2 {
		t.Fatalf("notes: %q", n)
	}
	if n := Notes(log, "9.9.9"); len(n) != 0 {
		t.Fatalf("no section: %q", n)
	}
}

// A beta takes its own section when there is one, else the section of the release it
// leads to; a stable release never borrows.
func TestNotesFor(t *testing.T) {
	log := []byte("# Changelog\n\n## 0.5.0.3-rc.2\n### en\n- rc2 only\n\n## 0.5.0.3\n### en\n- the release\n### ru\n- релиз\n")
	if n := NotesFor(log, "0.5.0.3-rc.1"); n["en"] != "- the release" || n["ru"] != "- релиз" {
		t.Fatalf("rc.1 borrows: %q", n)
	}
	if n := NotesFor(log, "0.5.0.3-rc.2"); n["en"] != "- rc2 only" {
		t.Fatalf("rc.2 has its own: %q", n)
	}
	if n := NotesFor(log, "0.5.0.4"); len(n) != 0 {
		t.Fatalf("a stable release without a section: %q", n)
	}
}

// The support desk knows the official build by this fingerprint (mikan-bot keeps a copy):
// a changed, an added or a removed release key changes it, and the desk must be told.
func TestKeyFingerprint(t *testing.T) {
	if got := KeyFingerprint(); got != "ddd9987739f7b9f1" {
		t.Fatalf("KeyFingerprint() = %s", got)
	}
}

// The first release key is retired for good: it lay in the CI secrets of the marketplace's
// repositories, and it never comes back into ReleaseKeys (nor so into installer/src/release.rs
// and install.sh, which the installer's tests hold to this list). Its text stays out of the
// tree: it is known here by KeyFingerprint of a list that holds it alone.
func TestRetiredKeyStaysOut(t *testing.T) {
	const retired = "f278e3dde3431658"
	for _, k := range ReleaseKeys {
		if sum := sha256.Sum256([]byte(k)); hex.EncodeToString(sum[:8]) == retired {
			t.Errorf("the retired first release key is back in ReleaseKeys: %s", k)
		}
	}
}

// A key out of the list signs nothing a build takes; a key made here stands in for the
// retired first release key. The build's own keys refuse its manifest and its index, and so
// do the keys left after a key is taken out, while a list that still holds it (a build from
// before) takes both, as it takes the key that stays.
func TestRetiredKeyIsRefused(t *testing.T) {
	retiredPub, retired, _ := ed25519.GenerateKey(rand.Reader)
	keptPub, kept, _ := ed25519.GenerateKey(rand.Reader)
	data := manifest(t)
	index := []byte(`{"schema":1,"releases":[{"version":"0.3.9","channel":"stable","manifest":"https://x/m.json","from":"0.3.0"}]}`)
	for name, keys := range map[string][]ed25519.PublicKey{"the build's": TrustedKeys(), "the kept": {keptPub}} {
		if _, err := Parse(data, Sign(data, retired), keys...); !errors.Is(err, ErrSignature) {
			t.Errorf("%s keys take a manifest of the retired key: %v", name, err)
		}
		if _, err := ParseIndex(index, Sign(index, retired), keys...); !errors.Is(err, ErrSignature) {
			t.Errorf("%s keys take an index of the retired key: %v", name, err)
		}
	}
	for _, priv := range []ed25519.PrivateKey{retired, kept} {
		if _, err := Parse(data, Sign(data, priv), retiredPub, keptPub); err != nil {
			t.Errorf("a manifest of a listed key: %v", err)
		}
		if _, err := ParseIndex(index, Sign(index, priv), retiredPub, keptPub); err != nil {
			t.Errorf("an index of a listed key: %v", err)
		}
	}
}
