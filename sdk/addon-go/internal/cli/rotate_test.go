package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
)

var update = flag.Bool("update", false, "write testdata/addons-v3/rotate-cli.json anew")

// checkRotated wants the project and the key store of a rotation from old that is over.
func (a *author) checkRotated(old ed25519.PrivateKey) rotateDoc {
	a.t.Helper()
	next := a.key("acme")
	raw := a.read(rotateFile)
	doc, err := readRotateDoc([]byte(raw), "acme")
	if err != nil {
		a.t.Fatal(err)
	}
	if doc.OldFP != fp(old) {
		a.t.Errorf("the document is from %s, not from %s", doc.OldFP, fp(old))
	}
	sig, err := addontrust.ParseSigFile([]byte(a.read(rotateFile + signatureSuffix)))
	if err != nil {
		a.t.Fatal(err)
	}
	if err := addontrust.Verify(addontrust.ContextPublisherRotate, keystore.PublicOf(old), []byte(raw), sig); err != nil {
		a.t.Error(err)
	}
	p, err := openProject(a.dir)
	if err != nil {
		a.t.Fatal(err)
	}
	if named := p.manifest.Publisher.Key; named != doc.NewKey {
		a.t.Errorf("the manifest names %s, the document leads to %s", named, doc.NewKey)
	}
	if text, err := publicText(keystore.PublicOf(next)); err != nil || text != doc.NewKey {
		a.t.Errorf("the key store has %s, the document leads to %s: %v", text, doc.NewKey, err)
	}
	if !old.Equal(a.key(keystore.FormerAccount("acme", fp(old)))) {
		a.t.Error("the former key is lost")
	}
	if a.key(keystore.NextAccount("acme")) != nil {
		a.t.Error("the key store still has the key of a rotation that is over")
	}
	return *doc
}

// A former key is not one to change to: the panels take no way back.
func TestRotateToAFormerKey(t *testing.T) {
	a := newAuthor(t)
	a.mustRun("rotate", "--dir", a.dir)
	a.mustRun("sign", "--dir", a.dir)
	a.writeKey("former.pem", rfcKey(t))
	a.writeKey("now.pem", a.key("acme"))
	files := []string{"--key-file", filepath.Join(a.dir, "now.pem"), "--new-key-file", filepath.Join(a.dir, "former.pem")}
	a.refused("before", append([]string{"rotate", "--again", "--dir", a.dir}, files...)...)
}

// A document the panel would not take is refused before anything is signed by it.
func TestRotateRefusesWhatNoPanelTakes(t *testing.T) {
	for want, spoil := range map[string]func(doc string) string{
		"CRLF":           func(doc string) string { return strings.ReplaceAll(doc, "\n", "\r\n") },
		"at":             func(doc string) string { return strings.Replace(doc, `"at"`, `"at_all"`, 1) },
		"is no time":     func(doc string) string { return strings.Replace(doc, "T10:00:00Z", " 10:00", 1) },
		"no fingerprint": func(doc string) string { return strings.Replace(doc, `"SHA256:`, `"MD5:`, 1) },
	} {
		a := newAuthor(t)
		a.mustRun("rotate", "--dir", a.dir)
		doc := a.read(rotateFile)
		broken := spoil(doc)
		if broken == doc {
			t.Fatalf("%s: the document is as it was: %s", want, doc)
		}
		a.write(rotateFile, broken)
		a.refused(want, "rotate", "--again", "--dir", a.dir)
	}
}

func TestRotate(t *testing.T) {
	a := newAuthor(t)
	a.mustRun("rotate", "--dir", a.dir)
	first := a.checkRotated(rfcKey(t))
	if first.Seq != a.now.Unix() || first.At != "2026-12-01T10:00:00Z" {
		t.Errorf("seq %d at %s", first.Seq, first.At)
	}
	want := strings.Replace(testManifest, "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw=", first.NewKey, 1)
	if a.read(manifestFile) != want {
		t.Error("the manifest differs in more than the key")
	}
	a.mustRun("sign", "--dir", a.dir)

	// Once more by mistake, and then on purpose with a clock that has gone back.
	a.refused("--again", "rotate", "--dir", a.dir)
	second := a.key("acme")
	a.now = a.now.Add(-time.Hour)
	a.mustRun("rotate", "--dir", a.dir, "--again")
	if doc := a.checkRotated(second); doc.Seq != first.Seq+1 {
		t.Errorf("seq %d after %d", doc.Seq, first.Seq)
	}
	a.keptSecret(rfcKey(t), second, a.key("acme"))
}

// A run that ends at any step loses no key, and the next one brings the same rotation to its end.
func TestRotateGoesOnAfterAnyStep(t *testing.T) {
	whole := newAuthor(t)
	whole.memory.ops = 0
	whole.mustRun("rotate", "--dir", whole.dir)
	steps, named := whole.memory.ops, false
	for stop := 1; stop <= steps; stop++ {
		a := newAuthor(t)
		a.memory.ops, a.memory.stopAt = 0, stop
		a.refused(errStopped.Error(), "rotate", "--dir", a.dir)
		a.memory.stopAt = 0
		past := a.read(manifestFile) != testManifest
		goesOn(t, a)
		if !past || named {
			continue
		}
		// The first step past the files: the runs that ended between two of them.
		named = true
		for _, lost := range [][]string{{}, {rotateFile + signatureSuffix}, {rotateFile + signatureSuffix, rotateFile}} {
			a := newAuthor(t)
			a.memory.ops, a.memory.stopAt = 0, stop
			a.refused(errStopped.Error(), "rotate", "--dir", a.dir)
			a.memory.stopAt = 0
			a.write(manifestFile, testManifest)
			for _, name := range lost {
				if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			goesOn(t, a)
		}
	}
	if !named {
		t.Error("no run ended after the manifest had the new key")
	}
}

// goesOn runs rotate of a computer where the last run did not come to its end.
func goesOn(t *testing.T, a *author) {
	t.Helper()
	old, pending := rfcKey(t), a.key(keystore.NextAccount("acme"))
	if !old.Equal(a.key("acme")) && !old.Equal(a.key(keystore.FormerAccount("acme", fp(old)))) {
		t.Error("the old key is lost")
	}
	if pending != nil || old.Equal(a.key("acme")) {
		a.mustRun("rotate", "--dir", a.dir)
	}
	a.checkRotated(old)
	if pending != nil && !pending.Equal(a.key("acme")) {
		t.Error("the second run has made a third key")
	}
	if n := len(a.memory.entries); n != 2 {
		t.Errorf("the key store has %d keys", n)
	}
}

// Another addon of the namespace goes over to the same key by the same document.
func TestRotateFollows(t *testing.T) {
	a := newAuthor(t)
	a.mustRun("rotate", "--dir", a.dir)
	other := newAuthor(t)
	other.memory = a.memory
	entries := maps.Clone(a.memory.entries)
	other.refused("copy its "+rotateFile, "rotate", "--dir", other.dir)

	delete(a.memory.entries, keystore.NextAccount("acme"))
	other.write(rotateFile, a.read(rotateFile))
	other.write(rotateFile+signatureSuffix, opensslSig)
	other.refused("does not sign", "rotate", "--dir", other.dir)
	other.write(rotateFile+signatureSuffix, a.read(rotateFile+signatureSuffix))
	other.mustRun("rotate", "--dir", other.dir)
	other.checkRotated(rfcKey(t))
	if other.read(rotateFile) != a.read(rotateFile) || !maps.Equal(entries, a.memory.entries) {
		t.Error("the second project has a rotation of its own")
	}
}

func TestRotateByFiles(t *testing.T) {
	a := newAuthor(t)
	a.memory.entries = nil // nothing may be written there
	_, next, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	oldFile, newFile := a.writeKey("old.pem", rfcKey(t)), a.writeKey("new.pem", next)
	args := []string{"rotate", "--dir", a.dir, "--key-file", oldFile, "--new-key-file"}
	a.refused("names the new key already", append(args, oldFile)...)
	a.mustRun(append(args, newFile)...)
	a.mustRun("sign", "--dir", a.dir, "--key-file", newFile)
	a.refused("--again", append(args, newFile)...)
	a.refused("the new key is the old one", "rotate", "--dir", a.dir, "--key-file", newFile, "--new-key-file", newFile, "--again")
	a.keptSecret(rfcKey(t), next)
}

// A document that leads from the key of the project is the rotation of all the addons of the
// namespace: it is followed or refused, but no other one takes its place and no third key is made.
func TestRotateFollowsByFiles(t *testing.T) {
	_, next, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first := newAuthor(t)
	first.memory.entries = map[string]string{}
	oldFile, newFile := first.writeKey("old.pem", rfcKey(t)), first.writeKey("new.pem", next)
	first.mustRun("rotate", "--dir", first.dir, "--key-file", oldFile, "--new-key-file", newFile)
	_, third, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thirdFile := first.writeKey("third.pem", third)
	doc, sig := first.read(rotateFile), first.read(rotateFile+signatureSuffix)
	byFiles := []string{"--key-file", oldFile, "--new-key-file", newFile}
	for name, c := range map[string]struct {
		args    []string
		sig     string
		stored  ed25519.PrivateKey
		refusal string
	}{
		"both files":                     {byFiles, sig, nil, ""},
		"the new key alone":              {byFiles[2:], sig, nil, ""},
		"the new key in the store":       {nil, sig, next, ""},
		"a run cut before the signature": {byFiles, "", nil, ""},
		"no new key":                     {byFiles[:2], sig, nil, "pass the file of that key with --new-key-file"},
		"the old key in the store":       {nil, sig, rfcKey(t), "pass the file of that key with --new-key-file"},
		"another new key":                {[]string{"--key-file", oldFile, "--new-key-file", thirdFile}, sig, nil, "every addon of acme goes over by one document"},
		"another signature":              {byFiles, opensslSig, nil, "does not sign"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAuthor(t)
			a.now = first.now.Add(time.Hour)
			a.memory.entries = map[string]string{}
			if c.stored != nil {
				if err := keystore.New(a.memory).Create("acme", c.stored); err != nil {
					t.Fatal(err)
				}
			}
			a.write(rotateFile, doc)
			if c.sig != "" {
				a.write(rotateFile+signatureSuffix, c.sig)
			}
			kept := maps.Clone(a.memory.entries)
			args := append([]string{"rotate", "--dir", a.dir}, c.args...)
			want := first.read(manifestFile)
			if c.refusal == "" {
				a.mustRun(args...)
				if a.read(rotateFile+signatureSuffix) != sig {
					t.Error("the signature is not that of the first project")
				}
			} else {
				a.refused(c.refusal, args...)
				want = testManifest
			}
			if a.read(manifestFile) != want || a.read(rotateFile) != doc || !maps.Equal(kept, a.memory.entries) {
				t.Error("the manifest, the document or the key store is not as it should be")
			}
			a.keptSecret(rfcKey(t), next)
		})
	}
}

func TestRotateRefusesABrokenDocument(t *testing.T) {
	a := newAuthor(t)
	for _, doc := range []string{
		"{}", "no json", `{"format": 3, "ns": "beta", "old_fp": "", "new_key": "", "seq": 1, "at": ""}`,
		`{"format": 3, "ns": "acme", "old_fp": "", "new_key": "ed25519:AAAA", "seq": 1, "at": ""}`,
	} {
		a.write(rotateFile, doc)
		a.refused("delete the file", "rotate", "--dir", a.dir)
	}
	if len(a.memory.entries) != 1 || a.read(manifestFile) != testManifest {
		t.Error("a refused rotation has changed something")
	}
}

// rotateVectors is testdata/addons-v3/rotate-cli.json, which v3trust of the panel reads too.
type rotateVectors struct {
	Comment string `json:"_comment"`
	NS      string `json:"ns"`
	// Keys are the publisher's, oldest first.
	Keys      []string         `json:"keys"`
	Rotations []rotationVector `json:"rotations"`
}

// rotationVector is a rotation as the publisher's document has it: base64 of the bytes and the
// signature.
type rotationVector struct {
	Doc string `json:"doc"`
	Sig string `json:"sig"`
}

const rotateVectorsComment = "Two rotations of one publisher's key that mikan-addon rotate has made, as the rotations of a publisher's doc have them (spec §2.6). The panel follows the chain in internal/panel/addons/v3trust. The private keys were thrown away. Written by go test ./internal/cli -run TestRotateVectors -update in sdk/addon-go."

// The chain of the vectors is what the CLI writes today, and each key signs the way to the next.
func TestRotateVectors(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "testdata", "addons-v3", "rotate-cli.json")
	if *update {
		writeRotateVectors(t, path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v rotateVectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Rotations) != 2 || len(v.Keys) != 3 {
		t.Fatalf("%d rotations of %d keys", len(v.Rotations), len(v.Keys))
	}
	for i, r := range v.Rotations {
		raw, err := base64.StdEncoding.DecodeString(r.Doc)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := readRotateDoc(raw, v.NS)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := json.MarshalIndent(doc, "", "  "); err != nil || string(again)+"\n" != string(raw) {
			t.Errorf("rotation %d is not in the form the CLI writes: %v", i, err)
		}
		pub, err := addontrust.ParsePublisherKey(v.Keys[i])
		if err != nil {
			t.Fatal(err)
		}
		sig, err := addontrust.ParseSig(r.Sig)
		if err != nil {
			t.Fatal(err)
		}
		if err := addontrust.Verify(addontrust.ContextPublisherRotate, pub, raw, sig); err != nil || doc.NewKey != v.Keys[i+1] {
			t.Errorf("rotation %d leads to %s: %v", i, doc.NewKey, err)
		}
	}
}

func writeRotateVectors(t *testing.T, path string) {
	t.Helper()
	a := newAuthor(t)
	// A key of its own: the first one is no key of RFC 8032, which anybody has.
	a.memory.entries = map[string]string{}
	a.mustRun("key", "new", "acme")
	keyText := func() string {
		text, err := publicText(keystore.PublicOf(a.key("acme")))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	v := rotateVectors{Comment: rotateVectorsComment, NS: "acme", Keys: []string{keyText()}}
	a.write(manifestFile, strings.Replace(testManifest, "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw=", keyText(), 1))
	for range 2 {
		a.mustRun("rotate", "--dir", a.dir, "--again")
		v.Keys = append(v.Keys, keyText())
		v.Rotations = append(v.Rotations, rotationVector{
			Doc: base64.StdEncoding.EncodeToString([]byte(a.read(rotateFile))),
			Sig: strings.TrimSpace(a.read(rotateFile + signatureSuffix)),
		})
		a.now = a.now.AddDate(0, 0, 7)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}
