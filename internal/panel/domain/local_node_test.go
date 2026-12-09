package domain

import (
	"context"
	"crypto/x509"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A panel installed alone (no node 1) that gets its own node later sees it seeded as a node
// the admin adds: the default mode for new nodes, and the default inbounds in auto mode,
// though the remote nodes have inbounds of their own. Once, and nothing else changes.
func TestLocalNodeAddedLater(t *testing.T) {
	for _, mode := range []string{NodeModeAuto, NodeModeManual} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			now := time.Unix(1_800_000_000, 0)
			st := openWithoutLocalNode(t)
			set := settings.New(st.Q)
			if err := settings.Set(ctx, set, settings.KeyDefaultNodeMode, mode); err != nil {
				t.Fatal(err)
			}
			if err := Seed(ctx, st, now); err != nil {
				t.Fatal(err)
			}
			panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)
			remote, _, err := AddNode(ctx, st, panel, NodeInput{Name: "NL", Host: "198.51.100.10", Mode: NodeModeAuto}, now)
			if err != nil {
				t.Fatal(err)
			}
			// More starts without the own node: the remote node's inbounds mark the panel set up.
			if err := Seed(ctx, st, now); err != nil {
				t.Fatal(err)
			}
			remoteBefore := nodeInbounds(t, st, remote.ID)

			// The installer's command adds the node: the store makes its row on the next start.
			addLocalNodeRow(t, st, now)
			for range 2 {
				if err := Seed(ctx, st, now.Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			n1, err := st.Q.GetNode(ctx, store.LocalNode)
			if err != nil {
				t.Fatal(err)
			}
			own := nodeInbounds(t, st, store.LocalNode)
			wantOwn := 0
			if mode == NodeModeAuto {
				wantOwn = len(MissingDefaultPresets(nil))
			}
			if n1.Mode != mode || len(own) != wantOwn {
				t.Errorf("own node in %q with %d inbounds, want %q with %d", n1.Mode, len(own), mode, wantOwn)
			}
			if after := nodeInbounds(t, st, remote.ID); len(after) != len(remoteBefore) {
				t.Errorf("the remote node's inbounds went from %d to %d", len(remoteBefore), len(after))
			}
			if absent, _, err := settings.Get[bool](ctx, set, settings.KeyLocalNodeAbsent); err != nil || absent {
				t.Errorf("the panel still counts as one without its node: %v %v", absent, err)
			}
		})
	}
}

// A panel that always had its own node is seeded as before: an own node left without
// inbounds by its admin gets none back on a start, whatever the other nodes have.
func TestOwnNodeWithoutInboundsStaysEmpty(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := Seed(ctx, st, now); err != nil {
		t.Fatal(err)
	}
	if len(nodeInbounds(t, st, store.LocalNode)) == 0 {
		t.Fatal("a fresh install got no default inbounds")
	}
	if _, err := st.DB.ExecContext(ctx, "DELETE FROM inbounds WHERE node_id = $1", store.LocalNode); err != nil {
		t.Fatal(err)
	}
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)
	if _, _, err := AddNode(ctx, st, panel, NodeInput{Name: "NL", Host: "198.51.100.10"}, now); err != nil {
		t.Fatal(err)
	}
	if err := Seed(ctx, st, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if own := nodeInbounds(t, st, store.LocalNode); len(own) != 0 {
		t.Errorf("the own node got %d inbounds back", len(own))
	}
	if absent, _, err := settings.Get[bool](ctx, settings.New(st.Q), settings.KeyLocalNodeAbsent); err != nil || absent {
		t.Errorf("a panel with its node counts as one without: %v %v", absent, err)
	}
}

// openWithoutLocalNode is the store of a panel installed alone: no row of node 1.
func openWithoutLocalNode(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.ExecContext(context.Background(), "DELETE FROM nodes WHERE id = $1", store.LocalNode); err != nil {
		t.Fatal(err)
	}
	return st
}

// addLocalNodeRow makes node 1 the way the store does on opening with its node.
func addLocalNodeRow(t *testing.T, st *store.Store, now time.Time) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), "INSERT INTO nodes(id,created_at,updated_at) VALUES($1,$2,$2)", store.LocalNode, now.Unix()); err != nil {
		t.Fatal(err)
	}
}

func nodeInbounds(t *testing.T, st *store.Store, id int64) []db.Inbound {
	t.Helper()
	ins, err := st.Q.ListNodeInbounds(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ins
}
