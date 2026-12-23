package cli

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
)

func TestKeyCommands(t *testing.T) {
	a := newAuthor(t)
	made := a.mustRun("key", "new", "beta")
	if a.key("beta") == nil || !strings.Contains(made, fp(a.key("beta"))) {
		t.Errorf("key new has printed %q", made)
	}
	a.refused("another key", "key", "new", "beta")

	// The key and the fingerprint OpenSSL gives by the commands of publish.mdx.
	shown := a.mustRun("key", "show", "acme")
	for _, want := range []string{"ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw=", "SHA256:OfcT0KZEJT8EUpQhufUbmwiXnQgpWVnE85kO5hf1E58"} {
		if !strings.Contains(shown, want) {
			t.Errorf("key show has printed %q without %q", shown, want)
		}
	}
	file := a.writeKey("key.pem", rfcKey(t))
	a.mustRun("key", "import", "gamma", file)
	if !rfcKey(t).Equal(a.key("gamma")) {
		t.Error("key import has not stored the key")
	}
	a.refused("another key", "key", "import", "beta", file)
	a.refused("no such key", "key", "show", "nobody")
	a.keptSecret(rfcKey(t), a.key("beta"))

	exported := a.mustRun("key", "export", "beta")
	if code, _, stderr := a.run(exported, "key", "import", "delta", "-"); code != exitOK || !a.key("beta").Equal(a.key("delta")) {
		t.Errorf("import of what export printed: %d, %s", code, stderr)
	}
}

func TestUsage(t *testing.T) {
	a := newAuthor(t)
	for _, args := range [][]string{{}, {"nothing"}, {"key"}, {"key", "new"}, {"key", "new", "local"}, {"key", "new", "Acme"}, {"key", "show", "a\"b"}, {"sign", "more"}, {"sign", "--none"}} {
		if code, _, _ := a.run("", args...); code != exitUsage {
			t.Errorf("%q: exit code %d", args, code)
		}
	}
	for _, args := range [][]string{{"help"}, {"key", "help"}, {"sign", "-h"}} {
		if code, stdout, stderr := a.run("", args...); code != exitOK || stdout+stderr == "" {
			t.Errorf("%q: exit code %d", args, code)
		}
	}
}

func TestHintWithoutKeyStore(t *testing.T) {
	a := newAuthor(t)
	err := withKeyHint(keystore.ErrUnavailable)
	if err == nil || !strings.Contains(err.Error(), "--key-file") {
		t.Errorf("no key store: %v", err)
	}
	a.mustRun("sign", "--dir", a.dir, "--key-file", a.writeKey("key.pem", rfcKey(t)))
}

// A command that has told its reason itself gives its exit code alone.
func TestRelayTellsItsReasonOnce(t *testing.T) {
	t.Setenv("MIKAN_BOOTSTRAP_FILE", filepath.Join(t.TempDir(), "bootstrap"))
	code, _, stderr := newAuthor(t).run("", "relay")
	if code != exitFailed || strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "mikan: the relay") {
		t.Errorf("%d: %s", code, stderr)
	}
}

// A key given where the path of its file or a name belongs, as "$MIKAN_PUBLISHER_KEY" does it, is
// refused without a word of it.
func TestKeyInPlaceOfAPath(t *testing.T) {
	text, err := keystore.MarshalPEM(rfcKey(t))
	if err != nil {
		t.Fatal(err)
	}
	body := pkcs8Body(t, rfcKey(t))
	for _, key := range []string{string(text), strings.ReplaceAll(string(text), "\n", "\r\n"), body, base64.StdEncoding.EncodeToString(text)} {
		a := newAuthor(t)
		for _, args := range [][]string{
			{"sign", "--dir", a.dir, "--key-file", key},
			{"sign", "--dir", a.dir, "--key-file=" + key},
			{"sign", key},
			{"key", "import", "beta", key},
			{"key", "show", "--key-file", key, "acme"},
			{"key", "show", key},
			{"key", key},
			{"init", "--lang", "go", "--template", "events", "--dir", t.TempDir(), "--key-file", key, "acme/hello"},
			{"rotate", "--dir", a.dir, "--key-file", key},
			{"rotate", "--dir", a.dir, "--new-key-file", key},
			{key},
		} {
			code, stdout, stderr := a.run("", args...)
			if code != exitUsage || !strings.Contains(stderr, "a private key stands in the command line") {
				t.Errorf("%s with a key: exit code %d", args[0], code)
			}
			for line := range strings.Lines(key) {
				if strings.Contains(stdout+stderr, strings.TrimSpace(line)) {
					t.Errorf("%s has printed a part of the key", args[0])
				}
			}
		}
		a.keptSecret(rfcKey(t))
	}
}
