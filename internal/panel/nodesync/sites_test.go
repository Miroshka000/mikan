package nodesync

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// countingExec counts the statements of one name (sqlc's "-- name: X" line) that go through it.
type countingExec struct {
	db.DBTX
	name string
	n    int
}

func (c *countingExec) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.HasPrefix(query, "-- name: "+c.name+" ") {
		c.n++
	}
	return c.DBTX.ExecContext(ctx, query, args...)
}

// A batch's bytes by site go in one statement however many sites it has, and a site two slots
// of a subscription share is summed first: one INSERT cannot update the same row twice.
func TestSitesOfABatchGoInOneStatement(t *testing.T) {
	_, _, st, users, _ := setup(t)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	slot, _ := st.Q.GetSlot(ctx, u.SlotID.Int64)
	batch := nodeapi.Counters{Sites: map[string]map[string]nodeapi.Traffic{
		slot.Name: {"example.com": {Up: 10, Down: 100}, "example.org": {Up: 1, Down: 2}},
		"second":  {"example.com": {Up: 5, Down: 50}, "": {Up: 7}},
	}}
	owner := map[string]int64{slot.Name: u.ID, "second": u.ID}
	execs := &countingExec{DBTX: st.DB, name: "AddUserSites"}
	if err := countSites(ctx, db.New(execs), batch, owner, time.Now()); err != nil {
		t.Fatal(err)
	}
	if execs.n != 1 {
		t.Fatalf("the sites took %d statements", execs.n)
	}
	rows, err := st.Q.UserSites(ctx, db.UserSitesParams{UserID: u.ID, Since: 0, Lim: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("sites: %+v %v", rows, err)
	}
	if rows[0].Site != "example.com" || rows[0].Up != 15 || rows[0].Down != 150 || rows[1].Site != "example.org" || rows[1].Up != 1 {
		t.Fatalf("sites: %+v", rows)
	}
	empty := nodeapi.Counters{Sites: map[string]map[string]nodeapi.Traffic{"nobody's": {"x.com": {Up: 1}}}}
	if err := countSites(ctx, db.New(execs), empty, owner, time.Now()); err != nil || execs.n != 1 {
		t.Fatalf("a batch of nothing to keep: %v, %d statements", err, execs.n)
	}
}
