package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestBulkNodesToggleAndRestart(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()

	var localID, remoteID int64
	if err := st.DB.QueryRowContext(ctx, `INSERT INTO nodes (name, address, public_host, enabled, created_at, updated_at) VALUES ('Local', '', '127.0.0.1', 1, $1, $1) RETURNING id`, now.Unix()).Scan(&localID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRowContext(ctx, `INSERT INTO nodes (name, address, public_host, enabled, created_at, updated_at) VALUES ('DE', '1.2.3.4:8443', '1.2.3.4', 1, $1, $1) RETURNING id`, now.Unix()).Scan(&remoteID); err != nil {
		t.Fatal(err)
	}

	var in bulkNodesInput
	in.Body.IDs = []int64{localID, remoteID, remoteID, 999999}
	in.Body.Action = "disable"
	out, err := h.bulkNodes(ctx, &in)
	if err != nil {
		t.Fatalf("bulk disable: %v", err)
	}
	if out.Body.Affected != 2 || out.Body.Failed != 1 {
		t.Fatalf("got affected=%d failed=%d, want 2/1", out.Body.Affected, out.Body.Failed)
	}
	if len(out.Body.Results) != 3 || out.Body.Results[2].Error != "not_found" {
		t.Fatalf("unexpected results: %+v", out.Body.Results)
	}
	n, err := st.Q.GetNode(ctx, remoteID)
	if err != nil || n.Enabled != 0 {
		t.Fatalf("remote node enabled=%d err=%v, want 0", n.Enabled, err)
	}

	in.Body.IDs = []int64{remoteID}
	in.Body.Action = "enable"
	if out, err = h.bulkNodes(ctx, &in); err != nil || out.Body.Affected != 1 {
		t.Fatalf("bulk enable: out=%+v err=%v", out, err)
	}
	if n, err = st.Q.GetNode(ctx, remoteID); err != nil || n.Enabled != 1 {
		t.Fatalf("remote node enabled=%d err=%v, want 1", n.Enabled, err)
	}

	// Without a node syncer, bulk restart returns 409 nodes_disabled.
	in.Body.Action = "restart"
	if _, err = h.bulkNodes(ctx, &in); err == nil {
		t.Fatal("expected nodes_disabled error")
	} else if status, _, code := refusalOf(err); status != http.StatusConflict || code != "nodes_disabled" {
		t.Errorf("got (%d, %s), want (409, nodes_disabled)", status, code)
	}
}
