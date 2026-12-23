package v3trust_test

import (
	"errors"
	"testing"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// What a key has signed counts for this key alone. An online key that got out can sign the newest
// number there is, and the key that takes its place must not wait for a newer one: the
// revocations of the catalog would never reach a server that saw the stolen one's.
func TestSeenCountsByKey(t *testing.T) {
	r := v3trusttest.Catalog(now)
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := v3trusttest.Fingerprint(r.Key); root.Seen().Key != want {
		t.Errorf("the root is remembered by the key %q, want %q", root.Seen().Key, want)
	}
	older := r
	older.Seq = 1
	seen := root.Seen()
	if _, err := verifyRootOf(older, older.Files(), seen, now); !errors.Is(err, v3trust.ErrRolledBack) {
		t.Errorf("an older root of the same key: %v", err)
	}
	seen.Key = v3trusttest.Fingerprint(v3trusttest.Key("the catalog's former key"))
	if _, err := verifyRootOf(older, older.Files(), seen, now); err != nil {
		t.Errorf("a root of a new key after a newer one of the old key: %v", err)
	}

	keys := edited(r, "catalog_index", "", func(doc v3trusttest.Doc) {
		doc["timestamp_keys"] = []string{v3trusttest.KeyText(v3trusttest.Key("stolen online key")), v3trusttest.KeyText(v3trusttest.Key("catalog freshness"))}
	})
	root, err = verifyRoot(keys)
	if err != nil {
		t.Fatal(err)
	}
	stamp := func(key string, seq int64, seen v3trust.Seen) (*v3trust.Timestamp, error) {
		keys.Timestamp.Key, keys.Timestamp.Seq = v3trusttest.Key(key), seq
		files := keys.Files()
		return v3trust.VerifyTimestamp(root, files[v3trusttest.TimestampFile], files[v3trusttest.TimestampFile+v3trust.SignatureSuffix], seen, now)
	}
	last := now.Add(skew).Unix()
	stolen, err := stamp("stolen online key", last, v3trust.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	if want := v3trusttest.Fingerprint(v3trusttest.Key("stolen online key")); stolen.Seen().Key != want {
		t.Errorf("the freshness is remembered by the key %q, want %q", stolen.Seen().Key, want)
	}
	if _, err := stamp("stolen online key", last-1, stolen.Seen()); !errors.Is(err, v3trust.ErrRolledBack) {
		t.Errorf("an older freshness of the same key: %v", err)
	}
	if _, err := stamp("catalog freshness", now.Unix(), stolen.Seen()); err != nil {
		t.Errorf("a freshness of another key of the root after a newer one of the stolen key: %v", err)
	}
}

// The index of a source names the key it is signed with, for a panel that has only its address:
// SourceKey reads it before anything is verified, and VerifyRoot holds the index to it.
func TestSourceNamesItsKey(t *testing.T) {
	r := v3trusttest.Source(now)
	files := r.Files()
	key, err := v3trust.SourceKey(files[v3trusttest.RootFile])
	if err != nil || !key.Equal(v3trusttest.Public(r.Key)) {
		t.Fatalf("the key of the index: %v, %v", key, err)
	}
	if _, err := verifyRoot(r); err != nil {
		t.Errorf("an index that names its key: %v", err)
	}

	unnamed := edited(r, "source_index", "", func(doc v3trusttest.Doc) { delete(doc, "key") })
	if key, err := v3trust.SourceKey(unnamed.Files()[v3trusttest.RootFile]); key != nil || err != nil {
		t.Errorf("an index that names no key: %v, %v", key, err)
	}
	if _, err := verifyRoot(unnamed); err != nil {
		t.Errorf("an index that names no key: %v", err)
	}

	another := edited(r, "source_index", "", func(doc v3trusttest.Doc) { doc["key"] = v3trusttest.KeyText(v3trusttest.Key("somebody")) })
	_, err = verifyRoot(another)
	wantFault(t, err, "source_index", v3trust.ErrMalformed)

	for what, bad := range map[string]any{"no key of ed25519": "ed25519:AAAA", "the 32 bytes alone": "Z4QfL07dI/IRReSe6Gr76UcxxPoy4i2GiClBv8RcNuo=", "empty": "", "a number": 3} {
		broken := edited(r, "source_index", "", func(doc v3trusttest.Doc) { doc["key"] = bad })
		if key, err := v3trust.SourceKey(broken.Files()[v3trusttest.RootFile]); key != nil || !errors.Is(err, v3trust.ErrMalformed) {
			t.Errorf("%s: %v, %v", what, key, err)
		}
		if _, err := verifyRoot(broken); !errors.Is(err, v3trust.ErrMalformed) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := v3trust.SourceKey([]byte("<!doctype html>")); !errors.Is(err, v3trust.ErrMalformed) {
		t.Errorf("a page: %v", err)
	}

	// The keys of the catalog and of the registry are the build's: their roots name none.
	for name, own := range map[string]v3trusttest.Release{"catalog_index": v3trusttest.Catalog(now), "community_index": v3trusttest.Registry(now)} {
		named := edited(own, name, "", func(doc v3trusttest.Doc) { doc["key"] = v3trusttest.KeyText(own.Key) })
		_, err := verifyRoot(named)
		wantFault(t, err, name, v3trust.ErrMalformed)
	}
}

// A key is written in one form, which every reader of the documents takes.
func TestKeyText(t *testing.T) {
	for _, name := range []string{"source", "acme", "getmikan"} {
		key := v3trusttest.Key(name)
		if got, want := v3trust.KeyText(v3trusttest.Public(key)), v3trusttest.KeyText(key); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
