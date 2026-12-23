package v3store

import (
	"context"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// issued is the within of a session that writes nothing besides its token.
func issued(*db.Queries) error { return nil }

func accessRecord(token, iid string, epoch int64, at time.Time) v3auth.AccessRecord {
	return v3auth.AccessRecord{
		Hash: hashOf(token), IID: iid, Epoch: epoch, Digest: "sha256:build", Addr: bridgeAddr,
		CreatedAt: at, ExpiresAt: at.Add(v3auth.AccessTTL),
	}
}

func TestIssueAccessKeepsNewestOfEpoch(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	tokens := NewTokens(st)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0)
	// Three in the same second: the order of issue, not created_at, says which is oldest.
	for _, tok := range []string{"mat_a", "mat_b", "mat_c"} {
		if err := tokens.IssueAccess(ctx, accessRecord(tok, "subs", 2, at), v3auth.LiveAccessPerEpoch, issued); err != nil {
			t.Fatal(err)
		}
	}
	if err := tokens.IssueAccess(ctx, accessRecord("mat_prev", "subs", 1, at), v3auth.LiveAccessPerEpoch, issued); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.AccessByHash(ctx, hashOf("mat_a")); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("oldest token: err = %v, want ErrNotFound", err)
	}
	for _, tok := range []string{"mat_b", "mat_c", "mat_prev"} {
		rec, err := tokens.AccessByHash(ctx, hashOf(tok))
		if err != nil {
			t.Fatalf("%s: %v", tok, err)
		}
		if rec.IID != "subs" || rec.Addr != bridgeAddr || !rec.ExpiresAt.Equal(at.Add(v3auth.AccessTTL)) {
			t.Fatalf("%s = %+v", tok, rec)
		}
	}
}

// Only the hash is stored: a raw token in its place is refused by the table itself.
func TestTokensKeepOnlyHashes(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	rec := accessRecord("mat_x", "subs", 1, time.Unix(1_800_000_000, 0))
	rec.Hash = "mat_" + rec.Hash[:43]
	if err := NewTokens(st).IssueAccess(context.Background(), rec, 2, issued); err == nil {
		t.Fatal("a raw token was stored")
	}
}

func TestIssueAccessForUnknownInstallFails(t *testing.T) {
	st := openStore(t)
	if err := NewTokens(st).IssueAccess(context.Background(), accessRecord("mat_x", "nobody", 1, time.Now()), 2, issued); err == nil {
		t.Fatal("a token of no installation was stored")
	}
}

// A within that fails stores no token: the handshake's transaction commits whole or not at all.
func TestIssueAccessStoresNothingWhenWithinFails(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	refused := errors.New("refused")
	rec := accessRecord("mat_x", "subs", 1, time.Unix(1_800_000_000, 0))
	err := NewTokens(st).IssueAccess(context.Background(), rec, 2, func(q *db.Queries) error {
		if err := q.SetAddonInstallState(context.Background(), db.SetAddonInstallStateParams{Iid: "subs", State: "stopped", UpdatedAt: 2}); err != nil {
			return err
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_tokens`); n != 0 {
		t.Fatalf("%d tokens stored", n)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_installs WHERE state = 'running'`); n != 1 {
		t.Fatal("the write of within stayed")
	}
}

func TestDropInstallTokensDropsTokensAndInteractions(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	tokens := NewTokens(st)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0)
	for _, r := range []v3auth.AccessRecord{accessRecord("mat_1", "subs", 1, at), accessRecord("mat_2", "subs", 2, at), accessRecord("mat_o", "other", 1, at)} {
		if err := tokens.IssueAccess(ctx, r, 2, issued); err != nil {
			t.Fatal(err)
		}
	}
	addInteraction(t, st, "itx_s", "subs", 1_800_000_900)

	n, interactions, err := dropInstallTokens(ctx, st.Q, "subs")
	if err != nil || n != 2 || interactions != 1 {
		t.Fatalf("dropped %d tokens and %d interactions, %v; want 2 and 1", n, interactions, err)
	}
	if _, err := tokens.AccessByHash(ctx, hashOf("mat_1")); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("token after suspension: err = %v", err)
	}
	if _, err := NewInteractions(st.Q).InteractionByHash(ctx, "subs", hashOf("itx_s")); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("interaction after suspension: err = %v", err)
	}
	if _, err := tokens.AccessByHash(ctx, hashOf("mat_o")); err != nil {
		t.Fatalf("another installation's token went: %v", err)
	}
}

// addInteraction is the inbox item step 7 writes, of the account acc_alice (tg 42).
func addInteraction(t *testing.T, st *store.Store, token, iid string, expiresAt int64) {
	t.Helper()
	exec(t, st, `INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at)
		VALUES ($1, $2, 'acc_alice', 42, 'bot', 1, $3)`, hashOf(token), iid, expiresAt)
}

func TestInteractionByHash(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	addInteraction(t, st, "itx_live", "subs", 1_800_000_900)
	interactions := NewInteractions(st.Q)
	ctx := context.Background()

	it, err := interactions.InteractionByHash(ctx, "subs", hashOf("itx_live"))
	if err != nil {
		t.Fatal(err)
	}
	// Expired or not is the service's call: the row comes with its end.
	if it.Account != "acc_alice" || it.TgID != 42 || it.Source != v3auth.InteractionBot || it.ExpiresAt.Unix() != 1_800_000_900 {
		t.Fatalf("interaction = %+v", it)
	}
	// Another installation's itx_ is unknown, not someone else's subscriber.
	if _, err := interactions.InteractionByHash(ctx, "other", hashOf("itx_live")); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("other installation: err = %v, want ErrNotFound", err)
	}
}
