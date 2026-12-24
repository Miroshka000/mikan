package v3store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The suffixes of acme/referrals under publisherFP and otherFP are base32 of sha256 computed
// apart from the code (v3auth.TestIIDCandidatesAreTheNameThenItsSuffixes).
const (
	referralsSuffix      = "pncmrgkfngu7bkvhdmuvloyd574nnvpkgnx6gms2yxk2jmnwxkga"
	referralsOtherSuffix = "llylcl4xw7mvkxtqq4abjuzouaj4ftcttmgr3gwgo53xjdbevlha"
)

var iidNow = time.Unix(1_800_000_000, 0)

// pickIID gives the pair (ref, fp) an iid in a transaction of its own.
func pickIID(t *testing.T, st *store.Store, req IIDRequest) (IIDPick, error) {
	t.Helper()
	return pickIIDBy(st, req, func() time.Time { return iidNow })
}

func pickIIDBy(st *store.Store, req IIDRequest, clock func() time.Time) (IIDPick, error) {
	var pick IIDPick
	err := st.Tx(context.Background(), func(q *db.Queries) error {
		var err error
		pick, err = PickIID(context.Background(), q, req, clock)
		return err
	})
	return pick, err
}

func referrals() IIDRequest {
	return IIDRequest{Ref: "acme/referrals", PublisherFP: publisherFP, SourceKind: v3auth.SourceRegistry}
}

// addPair adds an installation of protocol 3 of ref under the key publisherFP as iid, removed
// at removedAt when it is not zero: of getmikan/* from the catalog, of any other from the registry.
func addPair(t *testing.T, st *store.Store, iid, ref string, removedAt int64) {
	t.Helper()
	state, removed := "running", any(nil)
	if removedAt != 0 {
		state, removed = "removed", removedAt
	}
	tier, source := "community", v3auth.SourceRegistry
	if v3auth.OfficialNamespace(ref) {
		tier, source = "official", v3auth.SourceCatalog
	}
	exec(t, st, `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind,
			manifest_sha256, created_at, updated_at, removed_at)
		VALUES ($1, $2, $3, $4, 3, '1.4.0', 'sha256:build', $5, $6, $7, 1, 1, $8)`,
		iid, ref, publisherFP, tier, state, string(source), addManifest(t, st, ref, "1.4.0"), removed)
}

func wantPick(t *testing.T, st *store.Store, req IIDRequest, want IIDPick) {
	t.Helper()
	got, err := pickIID(t, st, req)
	if err != nil || got != want {
		t.Fatalf("pick %+v, %v; want %+v", got, err, want)
	}
}

// A free name is the iid; a name another pair holds takes the pair's suffix, which grows while
// it is taken too (§2.2).
func TestPickIIDNameThenSuffix(t *testing.T) {
	st := openStore(t)
	wantPick(t, st, referrals(), IIDPick{IID: "referrals"})
	addPair(t, st, "referrals", "evil/referrals", 0)
	wantPick(t, st, referrals(), IIDPick{IID: "referrals-" + referralsSuffix[:4]})
	addPair(t, st, "referrals-"+referralsSuffix[:4], "evil/other", 0)
	wantPick(t, st, referrals(), IIDPick{IID: "referrals-" + referralsSuffix[:5]})
}

// Another key of the same ref is another pair (T9): a new iid of its own, nothing inherited.
func TestPickIIDOfAnotherKey(t *testing.T) {
	st := openStore(t)
	addPair(t, st, "referrals", "acme/referrals", 0)
	other := IIDRequest{Ref: "acme/referrals", PublisherFP: otherFP, SourceKind: v3auth.SourceRegistry}
	wantPick(t, st, other, IIDPick{IID: "referrals-" + referralsOtherSuffix[:4]})
}

// Until step 10 moves them, the ids of v1 and v2 are taken: the host's state, a grant of v2, an
// adapter's settings, and a namespace of the KV that v2 and v3 share. An empty namespace holds
// nothing.
func TestPickIIDPassesTheIDsOfV2(t *testing.T) {
	for name, take := range map[string]func(t *testing.T, st *store.Store, req *IIDRequest){
		"the host's state": func(_ *testing.T, _ *store.Store, req *IIDRequest) { req.HostIDs = []string{"other", "referrals"} },
		"a grant of v2": func(t *testing.T, st *store.Store, _ *IIDRequest) {
			exec(t, st, `INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('referrals', '2.0.0', '[]', 1)`)
		},
		"an adapter's settings": func(t *testing.T, st *store.Store, _ *IIDRequest) {
			exec(t, st, `INSERT INTO settings (key, value) VALUES ('addon.referrals', '{"enabled": true}')`)
		},
		"a namespace of the KV": func(t *testing.T, st *store.Store, _ *IIDRequest) {
			exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('referrals', 'cursor', '7', 1, 1)`)
		},
		"an expired value of the KV": func(t *testing.T, st *store.Store, _ *IIDRequest) {
			exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, expires_at, updated_at) VALUES ('referrals', 'k', 'v', 1, 1, 1)`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			req := referrals()
			take(t, st, &req)
			wantPick(t, st, req, IIDPick{IID: "referrals-" + referralsSuffix[:4]})
		})
	}
	st := openStore(t)
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('other', 'k', 'v', 1, 1)`)
	exec(t, st, `INSERT INTO settings (key, value) VALUES ('addons.referrals', '1')`)
	wantPick(t, st, referrals(), IIDPick{IID: "referrals"})
}

// What v1 and v2 left holds a name no more once the move of it is settled, but for a KV: that one is still
// somebody's data. An addon that failed to go over, or has not had its turn, keeps its name.
func TestPickIIDOnceTheMoveIsSettled(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES (repeat('a', 32), '3.0.0', 'update', 'none', 'keep', 1)`)
	exec(t, st, `INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('telegram', '2.0.0', '[]', 1)`)
	exec(t, st, `INSERT INTO settings (key, value) VALUES ('addon.telegram', '{"enabled": true}')`)
	official := IIDRequest{Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: v3auth.SourceCatalog, Given: "telegram", HostIDs: []string{"telegram"}}
	suffixed, _ := v3auth.IIDCandidates(official.Ref, publisherFP, v3auth.SourceCatalog)
	exec(t, st, `INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ('telegram', repeat('a', 32), 'pending', 2, 1)`)
	for _, open := range []string{`outcome = 'pending'`, `outcome = 'failed', code = 'internal'`} {
		exec(t, st, `UPDATE addon_migrations SET `+open)
		if _, err := pickIID(t, st, official); !errors.Is(err, ErrIIDTaken) {
			t.Errorf("%s: %v, want %v", open, err, ErrIIDTaken)
		}
	}
	for _, settled := range []string{"moved", "leftover", "removed"} {
		exec(t, st, `UPDATE addon_migrations SET outcome = $1, code = ''`, settled)
		wantPick(t, st, official, IIDPick{IID: "telegram"})
	}
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('telegram', 'k', 'v', 1, 1)`)
	if _, err := pickIID(t, st, official); !errors.Is(err, ErrIIDTaken) {
		t.Errorf("over the KV of another: %v, want %v", err, ErrIIDTaken)
	}
	official.Stopping = []string{"telegram"}
	wantPick(t, st, official, IIDPick{IID: suffixed[1]})
}

// The admin's own addon of v2 under an official name keeps it when it stops: the official one takes the name
// with a suffix.
func TestPickIIDOfAnOfficialAddonBesideAStoppedOne(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, state_reason, created_at, updated_at)
		VALUES ('telegram', 'local/telegram', 'local', 2, '', '', 'local', 'stopped', 'protocol_removed', 1, 1)`)
	suffixed, _ := v3auth.IIDCandidates("getmikan/telegram", publisherFP, v3auth.SourceCatalog)
	wantPick(t, st, IIDRequest{Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: v3auth.SourceCatalog, Given: "telegram"}, IIDPick{IID: suffixed[1]})
}

// The names of the official addons go to the catalog's getmikan/* alone, the catalog's iid of
// an official one as it is (§2.2). getmikan/* from anywhere else is refused, as the catalog
// alone has it (§2.1), and so is an iid named for anything but an official addon.
func TestPickIIDOfficialNames(t *testing.T) {
	st := openStore(t)
	registry := v3auth.SourceRegistry
	wantPick(t, st, IIDRequest{Ref: "acme/telegram", PublisherFP: publisherFP, SourceKind: registry}, IIDPick{IID: "telegram-dag2"})
	official := IIDRequest{Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: v3auth.SourceCatalog, Given: "telegram"}
	wantPick(t, st, official, IIDPick{IID: "telegram"})
	for name, req := range map[string]IIDRequest{
		"another namespace":           {Ref: "acme/telegram", PublisherFP: publisherFP, SourceKind: registry, Given: "telegram"},
		"getmikan from the registry":  {Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: registry},
		"the catalog's iid elsewhere": {Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: registry, Given: "telegram"},
		"getmikan of the admin's own": {Ref: "getmikan/cardlink", PublisherFP: publisherFP, SourceKind: v3auth.SourceLocal},
		"no id of the host":           {Ref: "getmikan/telegram", PublisherFP: publisherFP, SourceKind: v3auth.SourceCatalog, Given: "-telegram"},
		"no ref":                      {Ref: "telegram", PublisherFP: publisherFP, SourceKind: registry},
		"a name of capitals":          {Ref: "acme/Telegram", PublisherFP: publisherFP, SourceKind: registry},
	} {
		if got, err := pickIID(t, st, req); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// The catalog's iid in use by the official addon of v2 is not taken over before step 10.
	exec(t, st, `INSERT INTO settings (key, value) VALUES ('addon.telegram', '{}')`)
	if _, err := pickIID(t, st, official); !errors.Is(err, ErrIIDTaken) {
		t.Fatalf("a taken iid of the catalog: %v", err)
	}
}

// The pair's removed installation takes its row and iid back in its 30 days (§9.4), its KV
// with it; past them what is left goes, and the pair installs anew. An installation of the pair
// that is not removed is no new installation.
func TestPickIIDTakesTheRemovedRowBack(t *testing.T) {
	st := openStore(t)
	addPair(t, st, "referrals-x", "acme/referrals", iidNow.Add(-RemovedKeep).Add(time.Second).Unix())
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('referrals-x', 'k', 'v', 1, 1)`)
	wantPick(t, st, referrals(), IIDPick{IID: "referrals-x", Removed: true})

	exec(t, st, `UPDATE addon_installs SET removed_at = $1`, iidNow.Add(-RemovedKeep).Unix())
	wantPick(t, st, referrals(), IIDPick{IID: "referrals"})
	if n := countRows(t, st, `SELECT count(*) FROM addon_installs`) + countRows(t, st, `SELECT count(*) FROM addon_kv`); n != 0 {
		t.Fatalf("%d rows of the expired installation are left", n)
	}

	addPair(t, st, "referrals", "acme/referrals", 0)
	_, err := pickIID(t, st, referrals())
	var installed *InstalledError
	if !errors.As(err, &installed) || installed.IID != "referrals" {
		t.Fatalf("the pair installed: %v", err)
	}
}

// An official addon is getmikan's under any key (§2.4): removed under a key that was stolen, it is
// installed under the one a release of mikan has put in its place with the same row, iid and KV. Its
// iid is the only one it may have. Past the 30 days it installs anew, and one that is not removed is
// installed under the new key as well. Of any other author another key is another addon.
func TestPickIIDOfAnOfficialAddonUnderANewKey(t *testing.T) {
	st := openStore(t)
	const ref = "getmikan/telegram"
	renewed := IIDRequest{Ref: ref, PublisherFP: otherFP, SourceKind: v3auth.SourceCatalog, Given: "telegram"}
	addPair(t, st, "telegram", ref, iidNow.Add(-time.Hour).Unix())
	exec(t, st, `INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('telegram', 'k', 'v', 1, 1)`)
	for range 2 { // the second goes by the key the first has moved the row to
		wantPick(t, st, renewed, IIDPick{IID: "telegram", Removed: true})
		if n := countRows(t, st, `SELECT count(*) FROM addon_installs i JOIN addon_kv k ON k.addon_id = i.iid
			WHERE i.publisher_fp = $1 AND i.state = 'removed'`, otherFP); n != 1 {
			t.Fatalf("%d removed rows under the new key with their KV", n)
		}
	}

	exec(t, st, `UPDATE addon_installs SET publisher_fp = $1, removed_at = $2`, publisherFP, iidNow.Add(-RemovedKeep).Unix())
	wantPick(t, st, renewed, IIDPick{IID: "telegram"})

	addPair(t, st, "telegram", ref, 0)
	_, err := pickIID(t, st, renewed)
	var installed *InstalledError
	if !errors.As(err, &installed) || installed.IID != "telegram" {
		t.Fatalf("installed under the key before: %v", err)
	}

	addPair(t, st, "referrals", "acme/referrals", iidNow.Add(-time.Hour).Unix())
	other := referrals()
	other.PublisherFP = otherFP
	wantPick(t, st, other, IIDPick{IID: "referrals-" + referralsOtherSuffix[:4]})
}

// Whether the pair's removed row is still in its 30 days goes by the clock read under the lock
// of the row, never before it: the sweep, which passes over a row a transaction holds, may have
// deleted part of its KV meanwhile (RemovedKeep).
func TestPickIIDReadsTheClockUnderTheLock(t *testing.T) {
	st := openStore(t)
	addPair(t, st, "referrals-x", "acme/referrals", iidNow.Add(-time.Hour).Unix())
	var read, locked bool
	clock := func() time.Time {
		read = true
		_, err := st.DB.ExecContext(context.Background(), `SELECT 1 FROM addon_installs WHERE iid = 'referrals-x' FOR UPDATE NOWAIT`)
		var pgErr *pgconn.PgError
		locked = errors.As(err, &pgErr) && pgErr.Code == "55P03"
		return iidNow
	}
	pick, err := pickIIDBy(st, referrals(), clock)
	if err != nil || pick != (IIDPick{IID: "referrals-x", Removed: true}) {
		t.Fatalf("pick %+v, %v", pick, err)
	}
	if !read || !locked {
		t.Fatalf("the clock read %t, under the lock %t", read, locked)
	}
}
