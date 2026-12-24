package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"mikan/internal/release"
)

// fixture is a release directory: a signing key in RELEASE_SIGNING_KEY, a changelog with
// both languages and an installer binary for each architecture.
type fixture struct {
	t    *testing.T
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	dir  string
}

func newFixture(t *testing.T, changelog string) *fixture {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	trust(t, pub)
	f := &fixture{t: t, pub: pub, priv: private, dir: t.TempDir()}
	f.write("CHANGELOG.md", changelog)
	f.write("mikan-x86_64", "installer x86_64")
	f.write("mikan-aarch64", "installer aarch64")
	return f
}

// trust makes keys the release keys the tool trusts for the test.
func trust(t *testing.T, keys ...ed25519.PublicKey) {
	t.Helper()
	was := trustedKeys
	trustedKeys = func() []ed25519.PublicKey { return keys }
	t.Cleanup(func() { trustedKeys = was })
}

func (f *fixture) write(name, content string) string {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// args are a complete manifest command for version; extra flags go after them.
func (f *fixture) args(version string, extra ...string) []string {
	return append([]string{"-version", version, "-image", "ghcr.io/miroshka000/mikan", "-digest", "sha256:" + strings.Repeat("a", 64),
		"-changelog", filepath.Join(f.dir, "CHANGELOG.md"), "-out", filepath.Join(f.dir, "release"),
		"-asset", "x86_64=" + filepath.Join(f.dir, "mikan-x86_64"), "-asset", "aarch64=" + filepath.Join(f.dir, "mikan-aarch64")}, extra...)
}

// manifest runs the command and reads back what it signed.
func (f *fixture) manifest(args []string) (release.Manifest, error) {
	f.t.Helper()
	if err := makeManifest(args); err != nil {
		return release.Manifest{}, err
	}
	out := filepath.Join(f.dir, "release")
	data, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(out, "manifest.json.sig"))
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := release.Parse(data, string(sig), f.pub)
	if err != nil {
		f.t.Fatalf("the signed manifest does not parse: %v", err)
	}
	return m, nil
}

const changelog = "## 0.5.0.1\n### en\n- patch\n\n### ru\n- заплатка\n\n## 0.4.4\n### en\n- old\n\n### ru\n- старое\n"

// The tool signs with a release key the builds trust and with nothing else: what another key
// signs reaches no server. The fixture's key, made here, stands in for the retired first
// release key, which the builds' own list no longer holds.
func TestOnlyATrustedKeySigns(t *testing.T) {
	f := newFixture(t, changelog)
	trust(t, release.TrustedKeys()...)
	out := filepath.Join(f.dir, "release")
	for name, err := range map[string]error{
		"manifest": makeManifest(f.args("0.5.0.1")),
		"index":    makeIndex([]string{"-version", "0.5.0.1", "-from", "0.4.5", "-seed", "-out", out}),
		"goals":    makeGoals([]string{"-in", filepath.Join(out, "index.json"), "-out", out}),
		"sign":     signArchive([]string{"-in", filepath.Join(out, "addon-spec-3.0-rc.1.tgz"), "-sum", filepath.Join(out, "asset.sha256")}),
	} {
		if err == nil || !strings.Contains(err.Error(), "none of release.ReleaseKeys") {
			t.Errorf("%s with a key out of the list: %v", name, err)
		}
	}
	if written, _ := os.ReadDir(out); len(written) != 0 {
		t.Fatalf("written with a key out of the list: %v", written)
	}
}

func TestManifestCarriesOnlyAnExplicitInstallerRequirement(t *testing.T) {
	f := newFixture(t, changelog)
	// Without the flag a release asks for no installer: a failed self-update must not
	// block a patch the old installer can apply.
	m, err := f.manifest(f.args("0.5.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.5.0.1" || m.MinInstaller != "" || m.Notes["ru"] != "- заплатка" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m, err = f.manifest(f.args("0.5.0.1", "-min-installer", "0.5.0.0")); err != nil || m.MinInstaller != "0.5.0.0" {
		t.Fatalf("explicit installer requirement lost: %+v %v", m, err)
	}
	if err := makeManifest(f.args("0.5.0.1", "-min-installer", "0.5.0.1.2")); err == nil {
		t.Fatal("invalid installer version accepted")
	}
	if err := makeManifest(f.args("0.5.0.1", "-min-installer", "0.5.0.2")); err == nil {
		t.Fatal("installer newer than published binaries accepted")
	}
}

// The release workflow always passes -min-installer-file; the file is absent unless a
// release needs a newer installer.
func TestManifestReadsTheInstallerRequirementFromAFile(t *testing.T) {
	f := newFixture(t, changelog)
	file := filepath.Join(f.dir, "min-installer")
	m, err := f.manifest(f.args("0.5.0.1", "-min-installer-file", file))
	if err != nil || m.MinInstaller != "" {
		t.Fatalf("an absent file asks for an installer: %+v %v", m, err)
	}
	f.write("min-installer", "# 0.5.0.1 changes the compose file\n\n 0.5.0.0 \n")
	if m, err = f.manifest(f.args("0.5.0.1", "-min-installer-file", file)); err != nil || m.MinInstaller != "0.5.0.0" {
		t.Fatalf("the file's requirement lost: %+v %v", m, err)
	}
	if m, err = f.manifest(f.args("0.5.0.1", "-min-installer-file", file, "-min-installer", "0.5.0.0")); err != nil || m.MinInstaller != "0.5.0.0" {
		t.Fatalf("the same requirement twice: %+v %v", m, err)
	}
	if err := makeManifest(f.args("0.5.0.1", "-min-installer-file", file, "-min-installer", "0.4.5")); err == nil {
		t.Fatal("a flag and a file that disagree are accepted")
	}
	f.write("min-installer", "# only a comment\n")
	if m, err = f.manifest(f.args("0.5.0.1", "-min-installer-file", file)); err != nil || m.MinInstaller != "" {
		t.Fatalf("a file of comments asks for an installer: %+v %v", m, err)
	}
	f.write("min-installer", "0.5.0.0\n0.4.5\n")
	if err := makeManifest(f.args("0.5.0.1", "-min-installer-file", file)); err == nil {
		t.Fatal("two versions in the file are accepted")
	}
	f.write("min-installer", "latest\n")
	if err := makeManifest(f.args("0.5.0.1", "-min-installer-file", file)); err == nil {
		t.Fatal("a file without a version is accepted")
	}
}

// A host that could not replace its installer goes on with the old one unless the manifest says it
// may not, and the image of v3 would start past every check of the move.
func TestManifestOfV3NamesItsInstaller(t *testing.T) {
	f := newFixture(t, "## 3.0.0\n### en\n- v3\n\n### ru\n- v3\n\n## 0.5.4.0\n### en\n- before\n\n### ru\n- до\n")
	for _, args := range [][]string{
		f.args("3.0.0-rc.1"),
		f.args("3.0.0-rc.1", "-min-installer", "0.5.3.1"),
		f.args("3.0.0", "-min-installer-file", f.write("min-installer", "0.5.4.0\n")),
	} {
		if err := makeManifest(args); err == nil || !strings.Contains(err.Error(), "needs -min-installer") {
			t.Errorf("%q: %v", args[1], err)
		}
	}
	for version, installer := range map[string]string{"3.0.0-rc.1": "3.0.0-rc.1", "3.0.0": "3.0.0-rc.1", "0.5.4.0": ""} {
		if m, err := f.manifest(f.args(version, "-min-installer", installer)); err != nil || m.MinInstaller != installer {
			t.Errorf("%s with the installer %q: %+v %v", version, installer, m, err)
		}
	}
}

// A release without an architecture's installer would strand those servers on the old
// one; notes missing a language would show the panel nothing in it.
func TestManifestRequiresEveryArchitectureAndLanguage(t *testing.T) {
	f := newFixture(t, changelog)
	base := f.args("0.5.0.1")
	without := func(drop string) []string {
		var out []string
		for i := 0; i < len(base); i++ {
			if base[i] == "-asset" && strings.HasPrefix(base[i+1], drop+"=") {
				i++
				continue
			}
			out = append(out, base[i])
		}
		return out
	}
	for _, arch := range []string{"x86_64", "aarch64"} {
		err := makeManifest(without(arch))
		if err == nil || !strings.Contains(err.Error(), "no installer for "+arch) {
			t.Errorf("a release without %s: %v", arch, err)
		}
	}
	if err := makeManifest(f.args("0.5.0.1", "-asset", "riscv64="+filepath.Join(f.dir, "mikan-x86_64"))); err == nil {
		t.Error("an unknown architecture is accepted")
	}
	if err := makeManifest(f.args("0.5.0.1", "-asset", "x86_64="+filepath.Join(f.dir, "mikan-aarch64"))); err == nil {
		t.Error("an architecture given twice is accepted")
	}
	for name, log := range map[string]string{
		"en": "## 0.5.0.1\n### ru\n- заплатка\n",
		"ru": "## 0.5.0.1\n### en\n- patch\n",
		"":   "## 0.5.0.0\n### en\n- other\n### ru\n- другое\n",
	} {
		f.write("CHANGELOG.md", log)
		err := makeManifest(base)
		if err == nil || (name != "" && !strings.Contains(err.Error(), `"`+name+`" notes`)) {
			t.Errorf("notes without %q: %v", name, err)
		}
	}
}

// A bridge manifest names installers published under another tag; by default they come
// from the release's own tag.
func TestManifestInstallerURLFollowsTheTag(t *testing.T) {
	f := newFixture(t, changelog)
	m, err := f.manifest(f.args("0.4.4"))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Installer["x86_64"].URL; got != "https://github.com/Miroshka000/mikan/releases/download/v0.4.4/mikan-x86_64" {
		t.Fatal(got)
	}
	if got := m.Installer["aarch64"].URL; got != "https://github.com/Miroshka000/mikan/releases/download/v0.4.4/mikan-aarch64" {
		t.Fatal(got)
	}
	if m, err = f.manifest(f.args("0.4.4", "-tag", "v-bridge-0.5.0.0")); err != nil {
		t.Fatal(err)
	}
	if got := m.Installer["x86_64"].URL; got != "https://github.com/Miroshka000/mikan/releases/download/v-bridge-0.5.0.0/mikan-x86_64" {
		t.Fatal(got)
	}
}

// GitHub takes at most releaseBodyLimit characters as a release's text, and the betas of a
// version all add to its one section. The page keeps both languages while they fit; past
// that it keeps the English notes, cut at a line when even they do not fit, and points to
// the changelog at the tag. The signed manifest keeps every language whole.
func TestReleasePageFitsGitHub(t *testing.T) {
	page := func(f *fixture) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(f.dir, "release", "notes.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const whole = "https://github.com/Miroshka000/mikan/blob/v0.5.2.1-rc.14/CHANGELOG.md"

	f := newFixture(t, changelog)
	if _, err := f.manifest(f.args("0.5.0.1")); err != nil {
		t.Fatal(err)
	}
	if got := page(f); got != "- patch\n\n<details><summary>Русский</summary>\n\n- заплатка\n\n</details>\n" {
		t.Fatalf("a short section: %q", got)
	}

	en := strings.Repeat("- an English line of the notes\n", 2500)
	ru := strings.Repeat("- строка заметок на русском языке\n", 2500)
	f = newFixture(t, "## 0.5.2.1\n### en\n"+en+"\n### ru\n"+ru+"\n## 0.5.2.0\n### en\n- old\n\n### ru\n- старое\n")
	m, err := f.manifest(f.args("0.5.2.1-rc.14"))
	if err != nil {
		t.Fatal(err)
	}
	got := page(f)
	if n := utf8.RuneCountInString(got); n > releaseBodyLimit {
		t.Fatalf("%d characters", n)
	}
	if !strings.Contains(got, strings.TrimSpace(en)) || strings.Contains(got, "строка заметок") || !strings.Contains(got, whole) {
		t.Fatalf("both languages past the limit: %q", got[len(got)-200:])
	}
	if !strings.Contains(m.Notes["ru"], strings.TrimSpace(ru)) {
		t.Fatal("the manifest lost the Russian notes")
	}

	long := strings.Repeat("- a much longer English line of the notes, again and again\n", 3000)
	f = newFixture(t, "## 0.5.2.1\n### en\n"+long+"\n### ru\n- заплатка\n")
	if _, err := f.manifest(f.args("0.5.2.1-rc.14")); err != nil {
		t.Fatal(err)
	}
	got = page(f)
	if n := utf8.RuneCountInString(got); n > releaseBodyLimit {
		t.Fatalf("%d characters", n)
	}
	cut, link, ok := strings.Cut(got, "\n\n**")
	if !ok || !strings.Contains(link, whole) || !strings.HasPrefix(long, cut+"\n") || len(cut) < releaseBodyLimit/2 {
		t.Fatalf("English past the limit: %q … %q", got[:80], got[len(got)-200:])
	}
}
