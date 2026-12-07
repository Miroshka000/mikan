package subsrc

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"mikan/internal/panel/store/db"
)

// countingDB counts the queries of one name (sqlc's "-- name: X" line) that go through it.
type countingDB struct {
	db.DBTX
	name string
	n    int
}

func (c *countingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.HasPrefix(query, "-- name: "+c.name+" ") {
		c.n++
	}
	return c.DBTX.QueryContext(ctx, query, args...)
}

// The hosts reach reads to place a client in its balance groups are the ones its servers come
// with: a fetch reads them once, not twice.
func TestBalancedFetchReadsTheHostsOnce(t *testing.T) {
	e, u, _, _, _, _ := balanceEnv(t)
	queries := &countingDB{DBTX: e.st.DB, name: "ListHostsOfInbounds"}
	e.st.Q = db.New(queries)
	got, err := (&subscription{h: e.h, u: u, cfg: e.cfg}).Inbounds(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, in := range got {
		names = append(names, in.Label)
	}
	if want := []string{"x1", "solo1"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("servers: %v, want %v", names, want)
	}
	if queries.n != 1 {
		t.Fatalf("the hosts were read %d times", queries.n)
	}
}
