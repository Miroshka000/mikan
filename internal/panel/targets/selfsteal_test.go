package targets

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/scan"
)

// A remote node's own site is on that node's loopback: a check of another loopback port than
// the panel's goes to the node, by the literal address, and the node's refusal (it is no site
// of the node's) is a private target. The panel never dials its own loopback for it.
func TestCheckOfARemoteNodesOwnSite(t *testing.T) {
	d := newDeps(t, map[string]any{settings.KeyPanelPort: 1})
	ctx := context.Background()
	var asked []nodeapi.TargetCheckRequest
	d.CheckTarget = func(_ context.Context, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
		asked = append(asked, req)
		if req.Dest != "127.0.0.1:32767" {
			return nodeapi.TargetResult{}, &nodeapi.Error{Code: "bad_target"}
		}
		return nodeapi.TargetResult{Dest: req.Dest, SNI: req.SNI, OK: true, TLS13: true, H2: true}, nil
	}
	r, err := d.Check(ctx, "localhost:32767", "b.example.com")
	if err != nil || !r.OK || len(asked) != 1 || asked[0].Dest != "127.0.0.1:32767" || asked[0].SNI != "b.example.com" {
		t.Fatalf("the node's own site: %+v %v %+v", r, err, asked)
	}
	if _, err := d.Check(ctx, "127.0.0.1:22", "b.example.com"); !errors.Is(err, ErrPrivateDest) {
		t.Fatalf("a port the node refuses: %v", err)
	}
}

// Only the node's refusal says the site on its loopback is no target: a node that is out of
// reach, out of time or failing did not answer, and one older than the check is too old.
func TestCheckOfARemoteNodesOwnSiteTheNodeDidNotJudge(t *testing.T) {
	d := newDeps(t, map[string]any{settings.KeyPanelPort: 1})
	ctx := context.Background()
	for _, c := range []struct {
		node error
		want error
	}{
		{fmt.Errorf("%w: %w", nodeapi.ErrUnavailable, context.DeadlineExceeded), ErrNodeNoAnswer},
		{fmt.Errorf("%w: dial tcp: connection refused", nodeapi.ErrUnavailable), ErrNodeNoAnswer},
		{&nodeapi.StatusError{Method: "POST", Path: "/v1/targets/check", Status: 502}, ErrNodeNoAnswer},
		{&nodeapi.Error{Code: "bad_request", Message: "json: cannot unmarshal"}, ErrNodeNoAnswer},
		{&nodeapi.StatusError{Method: "POST", Path: "/v1/targets/check", Status: 404}, ErrNodeTooOld},
		{&nodeapi.Error{Code: "bad_target", Message: "dest must be a public host:port"}, ErrPrivateDest},
	} {
		d.CheckTarget = func(context.Context, nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
			return nodeapi.TargetResult{}, c.node
		}
		if _, err := d.Check(ctx, "127.0.0.1:32767", "b.example.com"); !errors.Is(err, c.want) {
			t.Errorf("the node said %v: got %v, want %v", c.node, err, c.want)
		}
	}
}

// A scan of a remote node offers its own site when the node has one, checked by the node
// under the node's domain; a node without one, or out of reach, offers none.
func TestScanOffersARemoteNodesOwnSite(t *testing.T) {
	ctx := context.Background()
	d := newDeps(t, nil)
	d.Neighbors = func(context.Context, string, int, scan.Options) ([]scan.Result, int, error) { return nil, 253, nil }
	var asked []nodeapi.TargetCheckRequest
	d.CheckTarget = func(_ context.Context, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
		asked = append(asked, req)
		return nodeapi.TargetResult{Dest: req.Dest, SNI: req.SNI, OK: true}, nil
	}
	remote := db.Node{ID: 2, Address: "203.0.113.9:8443", PublicHost: "203.0.113.9", Domain: "B.example.com", SelfStealPort: 32767}
	got, err := d.Scan(ctx, ScanRequest{Node: remote, SelfSteal: true})
	if err != nil || got.SelfSteal == nil || !got.SelfSteal.OK || len(asked) != 1 || asked[0].Dest != "127.0.0.1:32767" || asked[0].SNI != "b.example.com" {
		t.Fatalf("the own site: %+v %v %+v", got.SelfSteal, err, asked)
	}
	remote.SelfStealPort = 0
	if got, err = d.Scan(ctx, ScanRequest{Node: remote, SelfSteal: true}); err != nil || got.SelfSteal != nil || len(asked) != 1 {
		t.Fatalf("no site yet: %+v %v", got.SelfSteal, err)
	}
	remote.SelfStealPort = 32767
	d.CheckTarget = func(context.Context, nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
		return nodeapi.TargetResult{}, errors.New("node down")
	}
	if got, err = d.Scan(ctx, ScanRequest{Node: remote, SelfSteal: true}); err != nil || got.SelfSteal != nil {
		t.Fatalf("a node out of reach: %+v %v", got.SelfSteal, err)
	}
}
