package api

import (
	"net/http"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// matrixNodeOps are the operations on a node. Their scopes have no selectors: the admin gives an addon
// every node there is or none.
var matrixNodeOps = []matrixOp{
	{op: "node-health", objects: everyNode, missing: http.StatusOK}, // answeringNodes know every node
	{op: "node-auto-events", objects: everyNode},
	{op: "list-node-speedtests", objects: everyNode},
	{op: "get-node-cascade", objects: everyNode},
	{op: "get-node-routing", objects: everyNode},
	{op: "put-node-routing", objects: everyNode},
	{op: "set-node-balance", objects: everyNode},
	{op: "check-node", objects: everyNode},
	{op: "check-node-russia", objects: everyNode},
	{op: "check-node-geo", objects: everyNode},
	{op: "check-node-regions", objects: everyNode},
	{op: "run-node-speedtest", objects: everyNode},
}

// everyNode makes a remote node, past the wait for the speed test of another.
func everyNode(w *matrixWorld) matrixObjects {
	w.clock.Add(int64(speedTestCooldown / time.Second))
	return matrixObjects{in: w.made(v3auth.ResourceNode), missing: int64(matrixMissing)}
}
