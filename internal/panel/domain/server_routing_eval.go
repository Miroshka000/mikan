package domain

import (
	"context"
	"errors"
)

var errRoutingTODO = errors.New("server routing: not implemented yet")

// EvaluateRoute follows a connection through node id's rules as the node orders them
// (StagePrivate to StageDefault) and says where it leaves. A rule whose geo base the panel
// does not hold is StepUnknownGeo, and the test goes on past it.
func (r *Routing) EvaluateRoute(ctx context.Context, nodeID int64, in RouteTestInput) (RouteTestResult, error) {
	return RouteTestResult{}, errRoutingTODO
}
