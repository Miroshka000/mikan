package v3index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust"
)

// disk is the directory of what the panel keeps of the places across restarts; "" keeps nothing.
//
//	<place>.json       the record of a place: the root and the freshness it goes by
//	documents/<sha256> a document byte for byte: a root, a freshness, a doc, a manifest
//
// The documents come first and the record after them, by a rename: a crash between the two leaves
// the record before, whose documents are all there. So the newest seq seen and the chain it
// stands for are never apart.
type disk struct{ dir string }

// recordFormat is the form of a record. One of another form is as good as none.
const recordFormat = 1

// record is what the panel has taken of a place last. It is both the chain to go on with after a
// restart and what a newer one is compared with.
type record struct {
	Format    int             `json:"format"`
	Root      signedDocument  `json:"root"`
	Timestamp *signedDocument `json:"timestamp,omitempty"` // the catalog's alone
	// NewKey is the key a source signs with now in place of the pinned one, as the documents write a key,
	// "" for none: the source is closed until the admin takes it or an index by the pinned key is read.
	NewKey string `json:"new_key,omitempty"`
}

// signedDocument is a document with a signature: whose key signed it, its seq, the hex sha256 of
// its bytes and the signature as base64.
type signedDocument struct {
	Key    string `json:"key"`
	Seq    int64  `json:"seq"`
	SHA256 string `json:"sha256"`
	Sig    string `json:"sig"`
}

// seen is d as v3trust compares the next one with; nothing seen for none.
func (d *signedDocument) seen() v3trust.Seen {
	if d == nil {
		return v3trust.Seen{}
	}
	return v3trust.Seen{Key: d.Key, Seq: d.Seq, SHA256: d.SHA256}
}

const documentsDir = "documents"

// sha256Form is the name of a document: one read from a record that somebody spoilt leads nowhere
// else.
var sha256Form = regexp.MustCompile(`^[0-9a-f]{64}$`)

// record is the record of a place, the zero one when there is none or it cannot be read as one.
func (d disk) record(name string) (record, error) {
	if d.dir == "" {
		return record{}, nil
	}
	b, err := os.ReadFile(filepath.Join(d.dir, name+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, nil
	}
	if err != nil {
		return record{}, err
	}
	var r record
	if err := json.Unmarshal(b, &r); err != nil {
		return record{}, fmt.Errorf("%s.json: %w", name, err)
	}
	if r.Format != recordFormat {
		return record{}, fmt.Errorf("%s.json: format %d", name, r.Format)
	}
	return r, nil
}

func (d disk) putRecord(name string, r record) error {
	if d.dir == "" {
		return nil
	}
	r.Format = recordFormat
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return d.write(filepath.Join(d.dir, name+".json"), b)
}

// forget deletes the record of a place; its documents go with the next sweep.
func (d disk) forget(name string) error {
	if d.dir == "" {
		return nil
	}
	err := os.Remove(filepath.Join(d.dir, name+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// document is a kept document. Whoever reads it checks its sha256: the disk may have spoilt it.
func (d disk) document(sha256 string) ([]byte, bool) {
	if d.dir == "" || !sha256Form.MatchString(sha256) {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(d.dir, documentsDir, sha256))
	return b, err == nil
}

func (d disk) putDocument(sha256 string, b []byte) error {
	if d.dir == "" {
		return nil
	}
	if have, kept := d.document(sha256); kept && bytes.Equal(have, b) {
		return nil
	}
	return d.write(filepath.Join(d.dir, documentsDir, sha256), b)
}

func (d disk) write(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, b, 0o600)
}

// sweep deletes the documents that are not among those named and were written before the time
// given, and the records of no place: a document written since may be one of a chain that is being
// read. What a crash left of a write goes the same way.
func (d disk) sweep(documents, records map[string]bool, before time.Time) error {
	if d.dir == "" {
		return nil
	}
	return errors.Join(
		sweepDir(filepath.Join(d.dir, documentsDir), documents, "", before),
		sweepDir(d.dir, records, ".json", before))
}

// sweepDir deletes the files of dir, not its directories, that are none of keep with the ending ext
// and older than before.
func sweepDir(dir string, keep map[string]bool, ext string, before time.Time) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		name, named := strings.CutSuffix(e.Name(), ext)
		if e.IsDir() || named && keep[name] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue // gone since, or young
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recorded is the newest of its documents the panel has taken from p.
func (p *place) recorded() record {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen
}

// keepDocument keeps a verified document. A disk that takes no writes costs the panel a document
// to read again after a restart and closes nothing.
func (x *Index) keepDocument(sha256 string, b []byte) {
	if err := x.disk.putDocument(sha256, b); err != nil {
		x.log.Warn("addons: a document of protocol 3 is not kept", "sha256", sha256, "err", err)
	}
}

// keep makes c what p goes by from now on, after a restart too: the next one is no older. When the
// disk does not take the record, the panel remembers it until it stops. false: a newer one was taken since
// c was compared with what was seen (Take), and p goes on by that.
func (x *Index) keep(p *place, c *chain) bool {
	p.mu.Lock()
	if p.seen.overtakes(c.kept) {
		p.mu.Unlock()
		return false
	}
	same := p.seen.same(c.kept)
	p.seen = c.kept
	p.mu.Unlock()
	if same || p.record == "" {
		return true
	}
	if err := x.disk.putRecord(p.record, c.kept); err != nil {
		x.log.Warn("addons: what was seen of protocol 3 is not kept", "place", p.record, "err", err)
	}
	return true
}

// keepNewKey keeps that p, a source, signs with another key than the pinned one, "" for that it does not:
// neither a read that fails later nor a restart opens it again (keep does).
func (x *Index) keepNewKey(p *place, key string) {
	p.mu.Lock()
	same := p.seen.NewKey == key
	p.seen.NewKey = key
	seen := p.seen
	p.mu.Unlock()
	if same || p.record == "" {
		return
	}
	if err := x.disk.putRecord(p.record, seen); err != nil {
		x.log.Warn("addons: the new key of a source is not kept", "place", p.record, "err", err)
	}
}

// keyChanged is the *addons.KeyChangedError of a source that signs with a key the admin has not taken, nil
// for any other place.
func (p *place) keyChanged() error {
	if key := p.recorded().NewKey; key != "" {
		return &addons.KeyChangedError{Key: key}
	}
	return nil
}

func (r record) same(as record) bool {
	return r.NewKey == as.NewKey && r.Root == as.Root && *r.Timestamp.orNone() == *as.Timestamp.orNone()
}

func (d *signedDocument) orNone() *signedDocument {
	if d == nil {
		return &signedDocument{}
	}
	return d
}

// recall brings back what the disk has of p, once: what was seen, and the chain itself when it
// still holds. It does not after a release of mikan with another key or a higher floor of seq
// (v3trust.Origin): the chain is read anew then, and what was seen of that key counts on.
func (x *Index) recall(p *place) {
	p.recalled.Do(func() {
		if p.record == "" {
			return
		}
		r, err := x.disk.record(p.record)
		if err != nil {
			x.log.Warn("addons: what was seen of protocol 3 is not read", "place", p.record, "err", err)
			return
		}
		if r.NewKey == p.keyText() {
			r.NewKey = "" // the admin has taken it since
		}
		p.mu.Lock()
		p.seen = r
		p.mu.Unlock()
		if r.Root.SHA256 == "" {
			return
		}
		c, err := x.recallChain(p, r)
		if err != nil {
			x.log.Info("addons: a kept index of protocol 3 no longer holds", "place", p.record, "err", err)
			return
		}
		p.cache.Put(c)
	})
}

// recallChain verifies the chain of a record anew, as one from the network.
func (x *Index) recallChain(p *place, r record) (kept *chain, err error) {
	defer x.guard(p, &err)
	c, now := &chain{kept: r, docs: newLibrary()}, x.now()
	b, _ := x.disk.document(r.Root.SHA256)
	if c.root, err = v3trust.VerifyRoot(p.origin, b, []byte(r.Root.Sig), r.Root.seen(), now); err != nil {
		return nil, err
	}
	if r.Timestamp != nil {
		b, _ := x.disk.document(r.Timestamp.SHA256)
		if c.stamp, err = v3trust.VerifyTimestamp(c.root, b, []byte(r.Timestamp.Sig), r.Timestamp.seen(), now); err != nil {
			return nil, err
		}
	}
	return c, nil
}
