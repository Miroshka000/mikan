package v3store

import (
	"context"
	"testing"
)

// sourceKey is a key of a source as §2.3 writes one (the example of the source index's schema).
const sourceKey = "ed25519:MCowBQYDK2VwAyEAdgXKFkb0zJ/FQOy8knhcaMwjIQrbGff3rWFQYYY6LGU="

// What 0105 adds to a source holds together: a format is one of the two, that of protocol 3 comes
// with the key pinned for it, in the one form the host takes, and a seq counts for such a key.
func TestSchemaOfSources(t *testing.T) {
	st := openStore(t)
	addSource(t, st)
	var format int
	var key string
	var seq int64
	if err := st.DB.QueryRowContext(context.Background(), `SELECT format, key_v3, seq FROM addon_sources`).Scan(&format, &key, &seq); err != nil {
		t.Fatal(err)
	}
	if format != 2 || key != "" || seq != 0 {
		t.Errorf("a source of protocol 2: format %d, key_v3 %q, seq %d", format, key, seq)
	}
	for _, c := range []schemaCase{
		{"a format of nothing", `UPDATE addon_sources SET format = 1`, nil, "addon_sources_format"},
		{"protocol 3 without a key", `UPDATE addon_sources SET format = 3`, nil, "addon_sources_pinned"},
		{"a key of protocol 3 at a source of 2", `UPDATE addon_sources SET key_v3 = $1`, []any{sourceKey}, "addon_sources_pinned"},
		{"a key as protocol 2 writes one", `UPDATE addon_sources SET format = 3, key_v3 = 'Z4QfL07dI/IRReSe6Gr76UcxxPoy4i2GiClBv8RcNuo='`, nil, "addon_sources_key_v3"},
		{"a key with a bit past its end", `UPDATE addon_sources SET format = 3, key_v3 = replace($1, 'LGU=', 'LGV=')`, []any{sourceKey}, "addon_sources_key_v3"},
		{"a seq of protocol 2", `UPDATE addon_sources SET seq = 1`, nil, "addon_sources_seq"},
		{"a seq below zero", `UPDATE addon_sources SET format = 3, key_v3 = $1, seq = -1`, []any{sourceKey}, "addon_sources_seq"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
	exec(t, st, `UPDATE addon_sources SET format = 3, key_v3 = $1, seq = 18`, sourceKey)
}
