package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/jsonedit"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	rotateFormat = 3
	// rotateMax bounds the document (trust.yaml, publisher_rotate).
	rotateMax = 4 << 10
	// seqMax is the largest seq a document of trust v3 may have.
	seqMax = 1<<53 - 1
)

// rotateDoc is mikan.publisher.rotate.json (spec/addons/trust/publisher_rotate.schema.json).
type rotateDoc struct {
	Format int    `json:"format"`
	NS     string `json:"ns"`
	OldFP  string `json:"old_fp"`
	NewKey string `json:"new_key"`
	Seq    int64  `json:"seq"`
	At     string `json:"at"`
}

// rotation is a run of rotate. The order of its steps loses no key wherever it stops: the new key
// is stored before anything names it, the document is signed before the manifest has the new key,
// and the old key leaves its place last, for a FormerAccount. The next run goes on from there.
type rotation struct {
	*App
	p  *project
	ns string
	// current is the key the manifest names.
	current ed25519.PublicKey
	// doc is the document the project has, nil for none.
	doc    *rotateDoc
	docRaw []byte
	// newKeyFile is the new key of an author without a key store.
	newKeyFile string
}

func runRotate(_ context.Context, a *App, args []string) error {
	flags := a.newFlags("rotate")
	dir := flags.String("dir", ".", "the folder of the project")
	keyFile := flags.String("key-file", "", "a PEM file with the old key, instead of the key store")
	newKeyFile := flags.String("new-key-file", "", "a PEM file with the new key; without it the command makes one in the key store")
	again := flags.Bool("again", false, "change the key once more: a release has the document of the last change already")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	r, err := openRotation(a, *dir, *newKeyFile)
	if err != nil {
		return err
	}
	next, err := r.pendingKey()
	if err != nil {
		return err
	}
	leadsHere := r.doc != nil && r.docKey().Equal(r.current)
	if next != nil && r.current.Equal(keystore.PublicOf(next)) {
		if !leadsHere {
			return fmt.Errorf("%s names the new key already, and no %s leads to it: put the old key back into publisher.key and run rotate again", manifestFile, rotateFile)
		}
		if *newKeyFile == "" {
			return r.finish(next)
		}
	}
	if leadsHere && !*again {
		return fmt.Errorf("the key has been changed to %s, and %s says so: publish it with the next version; to change the key once more after that, pass --again",
			addontrust.Fingerprint(r.current), rotateFile)
	}
	if followed, err := r.follow(); followed || err != nil {
		return err
	}
	return r.rotate(*keyFile, next)
}

func openRotation(a *App, dir, newKeyFile string) (*rotation, error) {
	p, err := openProject(dir)
	if err != nil {
		return nil, err
	}
	ns, current, err := p.publisher()
	if err != nil {
		return nil, err
	}
	r := &rotation{App: a, p: p, ns: ns, current: current, newKeyFile: newKeyFile}
	raw, err := readFile(p.path(rotateFile), rotateMax)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := readRotateDoc(raw, ns)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; delete the file if no release has it", rotateFile, err)
	}
	r.doc, r.docRaw = doc, raw
	return r, nil
}

func readRotateDoc(raw []byte, ns string) (*rotateDoc, error) {
	var doc rotateDoc
	if err := addontrust.DecodeStrict(raw, rotateMax, &doc); err != nil {
		return nil, err
	}
	if doc.Format != rotateFormat || doc.NS != ns || doc.Seq < 1 || doc.Seq > seqMax {
		return nil, fmt.Errorf("not a rotation of %s of format %d", ns, rotateFormat)
	}
	if _, err := addontrust.ParsePublisherKey(doc.NewKey); err != nil {
		return nil, err
	}
	return &doc, nil
}

// docKey is the key the document of the project leads to.
func (r *rotation) docKey() ed25519.PublicKey {
	key, _ := addontrust.ParsePublisherKey(r.doc.NewKey) // readRotateDoc has read it
	return key
}

// pendingKey is the new key there is already: of the file, or of a run that has not come to its
// end. nil says that rotate has to make one.
func (r *rotation) pendingKey() (ed25519.PrivateKey, error) {
	if r.newKeyFile != "" {
		return keystore.ReadFile(r.newKeyFile)
	}
	key, err := r.Keys.Load(keystore.NextAccount(r.ns))
	if errors.Is(err, keystore.ErrNotFound) {
		return nil, nil
	}
	if errors.Is(err, keystore.ErrUnavailable) {
		return nil, fmt.Errorf("%w; without one make the new key with openssl genpkey -algorithm ed25519 outside of the repository and pass --key-file and --new-key-file", err)
	}
	return key, err
}

// follow brings the project of another addon of the namespace after a rotation that is over: its
// author has copied the document here, the old key has signed it, and the key store has the key it
// leads to. Every addon of a namespace goes over by one document.
func (r *rotation) follow() (bool, error) {
	if r.doc == nil || r.newKeyFile != "" || r.doc.OldFP != addontrust.Fingerprint(r.current) {
		return false, nil
	}
	key, err := r.Keys.Load(r.ns)
	if errors.Is(err, keystore.ErrNotFound) || err == nil && !r.docKey().Equal(keystore.PublicOf(key)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := r.p.checkSignature(addontrust.ContextPublisherRotate, r.current, rotateFile, r.docRaw); err != nil {
		return false, err
	}
	if err := r.nameKey(r.docKey()); err != nil {
		return false, err
	}
	r.sayDone(r.docKey())
	return true, nil
}

// rotate signs the way from the key the manifest names to next, which it makes when it is nil.
func (r *rotation) rotate(keyFile string, next ed25519.PrivateKey) error {
	old, from, err := r.publisherKey(r.ns, keyFile)
	if err != nil {
		return err
	}
	if err := matchKey(old, from, r.current); err != nil {
		return fmt.Errorf("%w; if another addon of %s has changed the key already, copy its %s and %s here and run rotate again",
			err, r.ns, rotateFile, rotateFile+signatureSuffix)
	}
	if next == nil {
		if _, next, err = ed25519.GenerateKey(rand.Reader); err != nil {
			return err
		}
		if err := r.Keys.Create(keystore.NextAccount(r.ns), next); err != nil {
			return err
		}
	}
	if next.Equal(old) {
		return errors.New("the new key is the old one")
	}
	if err := r.writeDoc(old, keystore.PublicOf(next)); err != nil {
		return err
	}
	if err := r.nameKey(keystore.PublicOf(next)); err != nil {
		return err
	}
	if r.newKeyFile != "" {
		r.sayDone(keystore.PublicOf(next))
		return nil
	}
	return r.finish(next)
}

// writeDoc writes the document from old to next with its signature by old.
func (r *rotation) writeDoc(old ed25519.PrivateKey, next ed25519.PublicKey) error {
	newKey, err := publicText(next)
	if err != nil {
		return err
	}
	now := r.Now().UTC()
	// seq grows along the chain of the publisher's rotations: the time does it without a counter,
	// but for a clock that has gone back.
	seq := now.Unix()
	if r.doc != nil {
		seq = max(seq, r.doc.Seq+1)
	}
	doc, err := json.MarshalIndent(rotateDoc{
		Format: rotateFormat, NS: r.ns, OldFP: addontrust.Fingerprint(r.current), NewKey: newKey,
		Seq: seq, At: now.Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	doc = append(doc, '\n')
	if _, err := readRotateDoc(doc, r.ns); err != nil {
		return err
	}
	sig, err := signature(addontrust.ContextPublisherRotate, old, r.current, doc)
	if err != nil {
		return err
	}
	if err := writeFile(r.p.path(rotateFile), doc); err != nil {
		return err
	}
	return writeFile(r.p.path(rotateFile+signatureSuffix), sig)
}

// nameKey puts key into publisher.key of the manifest and leaves the rest of the file as it is.
func (r *rotation) nameKey(key ed25519.PublicKey) error {
	text, err := publicText(key)
	if err != nil {
		return err
	}
	value, err := json.Marshal(text)
	if err != nil {
		return err
	}
	raw, err := jsonedit.Replace(r.p.raw, "/publisher/key", value)
	if err != nil {
		return err
	}
	if _, err := manifest.Parse(raw); err != nil {
		return fmt.Errorf("%s with the new key: %w", manifestFile, err)
	}
	return writeFile(r.p.path(manifestFile), raw)
}

// finish gives the namespace its new key in the key store, once the manifest has it.
func (r *rotation) finish(next ed25519.PrivateKey) error {
	if err := r.Keys.Replace(r.ns, next); err != nil {
		return err
	}
	if err := r.Keys.Delete(keystore.NextAccount(r.ns)); err != nil {
		return err
	}
	r.sayDone(keystore.PublicOf(next))
	r.say("The key store has it under %s and keeps the former one there was. Copy the new key outside of this computer (mikan-addon key export %s).", r.ns, r.ns)
	if keystore.FromEnv() {
		r.say("%s still has the former key: change it before the next signature.", keystore.EnvKey)
	}
	return nil
}

func (r *rotation) sayDone(next ed25519.PublicKey) {
	r.say("The publisher's key of %s is now %s.", r.ns, addontrust.Fingerprint(next))
	r.say("Sign %s anew (mikan-addon sign) and publish %s and %s with it.", manifestFile, rotateFile, rotateFile+signatureSuffix)
}
