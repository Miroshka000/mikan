package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"
)

// opensslSig is what the commands of publish.mdx, run by OpenSSL 3.5, write into the .sig of
// testManifest. Ed25519 gives one signature for one key and message, so the CLI has to give the
// same bytes.
const opensslSig = "ArGAfOO804K49hpVa9NXctdU7hDT+bYX74KnxIFXESPWrKndR41D1V2RycZLIH0uTIvEh5XvYsCEXB7kVZv4CA==\n"

func TestSignAsOpenSSL(t *testing.T) {
	a := newAuthor(t)
	a.write(manifestFile+signatureSuffix, opensslSig)
	a.mustRun("sign", "--check", "--dir", a.dir)
	a.write(manifestFile+signatureSuffix, "")
	a.mustRun("sign", "--dir", a.dir)
	if got := a.read(manifestFile + signatureSuffix); got != opensslSig {
		t.Errorf("the CLI signs %q", got)
	}
	if got := a.read(manifestFile); got != testManifest {
		t.Error("sign has changed the manifest")
	}
	a.keptSecret(rfcKey(t))
}

func TestSignRefuses(t *testing.T) {
	replace := func(old, value string) string {
		if !strings.Contains(testManifest, old) {
			t.Fatalf("no %q in the manifest", old)
		}
		return strings.Replace(testManifest, old, value, 1)
	}
	for name, c := range map[string]struct{ manifest, want string }{
		"a zero digest": {replace(testDigest, strings.Repeat("0", 64)), "all zeros"},
		"CRLF":          {strings.ReplaceAll(testManifest, "\n", "\r\n"), "CRLF"},
		"a local addon": {strings.Replace(replace("acme/hello", "local/hello"), `"ns": "acme"`, `"ns": "local"`, 1), "local addon"},
		"no bundle":     {replace("4b1d2c3e5f60718293a4b5c6d7e8f9000112233445566778899aabbccddeeff0\"}", testDigest+`"}, "contributes": {"ui": {"bundle": "sha256:`+testDigest+`"}}`), "no " + bundleFile},
		"no manifest":   {"{}", manifestFile},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAuthor(t)
			a.write(manifestFile, c.manifest)
			a.refused(c.want, "sign", "--dir", a.dir)
			if _, err := os.Stat(a.dir + "/" + manifestFile + signatureSuffix); err == nil {
				t.Error("there is a signature all the same")
			}
		})
	}

	a := newAuthor(t)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a.refused("another key", "sign", "--dir", a.dir, "--key-file", a.writeKey("other.pem", other))
	a.refused(signatureSuffix, "sign", "--check", "--dir", a.dir)
	a.mustRun("sign", "--dir", a.dir)
	a.write(manifestFile, replace("1.0.0", "1.0.1"))
	a.refused("has changed since", "sign", "--check", "--dir", a.dir)
	a.keptSecret(rfcKey(t), other)
}

func TestSignInCI(t *testing.T) {
	a := newAuthor(t)
	text, err := keystore.MarshalPEM(rfcKey(t))
	if err != nil {
		t.Fatal(err)
	}
	a.memory.entries = map[string]string{}
	a.refused("key new", "sign", "--dir", a.dir)
	t.Setenv(keystore.EnvKey, string(text))
	if out := a.mustRun("sign", "--dir", a.dir); !strings.Contains(out, keystore.EnvKey) || !strings.Contains(out, fp(rfcKey(t))) {
		t.Errorf("sign does not tell whose key it took: %q", out)
	}
	a.keptSecret(rfcKey(t))
}

func TestSignChecksTheBundle(t *testing.T) {
	b, err := os.ReadFile("../../uibundle/testdata/writers/gnu-tar-pax.tgz")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := uibundle.Read(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	a := newAuthor(t)
	with := func(hash string) string {
		return strings.Replace(testManifest, testDigest+`"}`, testDigest+`"}, "contributes": {"ui": {"bundle": "`+hash+`"}}`, 1)
	}
	a.write(bundleFile, string(b))
	a.write(manifestFile, with(bundle.SHA256))
	a.mustRun("sign", "--dir", a.dir)
	a.write(manifestFile, with("sha256:"+testDigest))
	a.refused("contributes.ui.bundle names", "sign", "--dir", a.dir)
	a.write(bundleFile, "no archive")
	a.refused(bundleFile, "sign", "--dir", a.dir)
}
