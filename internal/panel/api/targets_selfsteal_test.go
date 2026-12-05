package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// targetNodes is a node that scans and checks REALITY targets from its own network.
type targetNodes struct {
	NodeRuntime
	checked []int64
	req     nodeapi.TargetCheckRequest
}

func (n *targetNodes) ScanTargets(context.Context, int64, nodeapi.TargetScanRequest) (nodeapi.TargetScan, error) {
	return nodeapi.TargetScan{Results: []nodeapi.TargetResult{}}, nil
}

func (n *targetNodes) CheckTarget(_ context.Context, id int64, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
	n.checked, n.req = append(n.checked, id), req
	return nodeapi.TargetResult{Dest: req.Dest, SNI: req.SNI, CertValid: true, OK: true}, nil
}

// "Pick next to the server" offers a remote node's own site: its domain on its site on
// loopback, which the node alone reaches, so the node checks it.
func TestScanTargetsOffersARemoteNodesOwnSite(t *testing.T) {
	nodes := &targetNodes{}
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nodes })
	ctx := context.Background()
	n, err := f.st.CreateNode(ctx, db.CreateNodeParams{Name: "own", Address: "203.0.113.6:31234", PublicHost: "203.0.113.6", Domain: "own.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	port, err := domain.ClaimSelfStealPort(ctx, f.deps.Store, n.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	code, body := f.do(http.MethodPost, "/api/v1/inbounds/scan-targets?node_id="+strconv.FormatInt(n.ID, 10), "")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var out struct {
		SelfSteal *nodeapi.TargetResult `json:"self_steal"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	want := nodeapi.TargetCheckRequest{Dest: domain.SelfStealDest(port), SNI: "own.example.com"}
	if out.SelfSteal == nil || !out.SelfSteal.OK || !slices.Equal(nodes.checked, []int64{n.ID}) || nodes.req != want {
		t.Fatalf("the own site: %+v, the node asked: %v %+v", out.SelfSteal, nodes.checked, nodes.req)
	}
}
