package targets

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
	"mikan/internal/scan"
)

// A scan for a node abroad leaves out the sites under a Russian zone, whether the node or the
// panel scanned; a node whose country nobody said gets them all.
func TestScanLeavesOutForeignZones(t *testing.T) {
	ctx := context.Background()
	sites := []scan.Result{{Dest: "198.51.100.7:443", SNI: "shop.example.ru", OK: true}, {Dest: "198.51.100.8:443", SNI: "news.example.net", OK: true}}
	d := newDeps(t, nil)
	d.ScanTargets = func(context.Context, nodeapi.TargetScanRequest) (nodeapi.TargetScan, error) {
		return nodeapi.TargetScan{Scanned: 200, Results: sites}, nil
	}
	d.Neighbors = func(context.Context, string, int, scan.Options) ([]scan.Result, int, error) { return sites, 253, nil }
	remote := db.Node{ID: 2, Address: "203.0.113.9:8443", PublicHost: "203.0.113.9", Country: "NL"}
	for _, fromNode := range []bool{true, false} {
		if !fromNode {
			d.ScanTargets = func(context.Context, nodeapi.TargetScanRequest) (nodeapi.TargetScan, error) {
				return nodeapi.TargetScan{}, errors.New("node down")
			}
		}
		got, err := d.Scan(ctx, ScanRequest{Node: remote})
		if err != nil || len(got.Results) != 1 || got.Results[0].SNI != "news.example.net" {
			t.Fatalf("from the node %v: %+v %v", fromNode, got.Results, err)
		}
	}
	remote.Country = ""
	if got, err := d.Scan(ctx, ScanRequest{Node: remote}); err != nil || len(got.Results) != 2 {
		t.Fatalf("no country: %+v %v", got.Results, err)
	}
}
