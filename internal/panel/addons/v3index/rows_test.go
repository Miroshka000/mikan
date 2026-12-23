package v3index

import (
	"testing"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// The table of sources holds to the key: it is pinned only in place of the one the caller saw, the
// count of seq is that key's and never goes back, and another key starts it anew.
func TestRowsOfTheDatabase(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var rows Rows = st.Q
	ctx, first, second := t.Context(), v3trusttest.KeyText(v3trusttest.Key("source")), v3trusttest.KeyText(v3trusttest.Key("source 2"))
	s, err := st.Q.AddAddonSource(ctx, db.AddAddonSourceParams{Url: "https://source.example/index.json", Title: "Example", AddedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	pin := func(key, was string, want int64) {
		t.Helper()
		if n, err := rows.PinAddonSourceV3(ctx, db.PinAddonSourceV3Params{ID: s.ID, KeyV3: key, Was: was}); err != nil || n != want {
			t.Errorf("pin over %q: %d rows, %v, want %d", was, n, err, want)
		}
	}
	raise := func(key string, seq, want int64) {
		t.Helper()
		if err := rows.RaiseAddonSourceSeq(ctx, db.RaiseAddonSourceSeqParams{ID: s.ID, KeyV3: key, Seq: seq}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Q.GetAddonSource(ctx, s.ID); err != nil || got.Seq != want {
			t.Errorf("seq %d after %d, want %d, %v", got.Seq, seq, want, err)
		}
	}
	pin(first, second, 0)
	pin(first, "", 1)
	raise(first, 18, 18)
	raise(first, 17, 18)
	raise(second, 99, 18)
	pin(second, "", 0)
	pin(second, first, 1)
	raise(second, 1, 1)
	if got, err := st.Q.GetAddonSource(ctx, s.ID); err != nil || got.Format != addons.FormatV3 || got.KeyV3 != second || got.Key != "" {
		t.Errorf("the row: %+v, %v", got, err)
	}
	if held, err := st.Q.ListAddonSourceInstalls(ctx); err != nil || len(held) != 0 {
		t.Errorf("installed from it: %+v, %v", held, err)
	}
}
