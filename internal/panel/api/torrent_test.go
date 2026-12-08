package api

import (
	"context"
	"reflect"
	"testing"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/torrent"
)

// The blocker's exemptions name the exempt users alone, the newest first; one deleted since
// is left out.
func TestTorrentViewNamesTheExemptUsers(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ids := map[string]int64{}
	for _, name := range []string{"a", "b", "c", "d"} {
		var id int64
		if err := st.DB.QueryRowContext(ctx, "INSERT INTO users (name, sub_token, period_start, created_at, updated_at) VALUES ($1, $2, 1, 1, 1) RETURNING id",
			name, "token-"+name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	set := settings.New(st.Q)
	c := torrent.Default()
	c.Enabled, c.Exempt = true, []int64{ids["a"], ids["c"], ids["d"], ids["d"] + 100}
	if err := settings.Set(ctx, set, torrent.KeyConfig, c); err != nil {
		t.Fatal(err)
	}
	h := &handlers{d: Deps{Store: st, Settings: set}}
	v, err := h.torrentView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []TorrentUser{{ID: ids["d"], Name: "d"}, {ID: ids["c"], Name: "c"}, {ID: ids["a"], Name: "a"}}
	if !v.Enabled || !reflect.DeepEqual(v.Exempt, want) {
		t.Fatalf("exempt %+v, want %+v", v.Exempt, want)
	}
}
