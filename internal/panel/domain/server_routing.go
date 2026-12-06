package domain

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// WF-4 contract: the signatures below are fixed for the API (internal/panel/api), the nodes'
// sync (internal/panel/nodesync) and the cascade (cascade_sources.go). The bodies are the
// store's part of the work and replace errRoutingTODO.
var errRoutingTODO = errors.New("server routing: not implemented yet")

// Routing is the server's routing: external proxies, groups, profiles of rules and the
// profiles of each node. Every change is checked whole before it is saved: the refusals are
// *RoutingError (422) and *RoutingInUseError (409), and a change that sends a node's traffic
// through another node gives that node its relay and the source its key there (UseExit), in
// the same transaction, or is refused with the chain's routing_exit_* code.
type Routing struct {
	Store *store.Store
	// Geo are the panel's geo bases; nil: none, and a rule naming GEOSITE or GEOIP is refused
	// (routing_geo_missing).
	Geo GeoBases
	// Resolve looks a name up for the checks that judge where it leads (an external proxy's
	// server, the route test's host); nil: the system's resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Host is what listens on a node's server, for the relays the routing makes.
	Host HostLookup
	Now  func() time.Time
}

func (r *Routing) ListOutbounds(ctx context.Context) ([]EgressOutbound, error) {
	return []EgressOutbound{}, nil
}

func (r *Routing) CreateOutbound(ctx context.Context, in EgressOutboundInput) (EgressOutbound, error) {
	return EgressOutbound{}, errRoutingTODO
}

// UpdateOutbound replaces external proxy id; ErrNotFound when there is none.
func (r *Routing) UpdateOutbound(ctx context.Context, id int64, in EgressOutboundInput) (EgressOutbound, error) {
	return EgressOutbound{}, errRoutingTODO
}

// DeleteOutbound deletes external proxy id: *RoutingInUseError while a rule or a group names it.
func (r *Routing) DeleteOutbound(ctx context.Context, id int64) error {
	return errRoutingTODO
}

// OutboundSecret reads external proxy id with its secret, for a node alone (the probe);
// ErrNotFound when there is none.
func (r *Routing) OutboundSecret(ctx context.Context, id int64) (EgressOutboundSecret, error) {
	return EgressOutboundSecret{}, errRoutingTODO
}

// ExtFor is external proxy o as a node gets it (EXT-<id>), its secret included.
func ExtFor(o EgressOutboundSecret) nodeapi.ExtOutbound {
	return nodeapi.NormalizeExt(nodeapi.ExtOutbound{Name: nodeapi.ExtName(o.ID), Type: o.Type, Server: o.Server, Port: o.Port,
		IPVersion: o.IPVersion, Secret: o.Secret, ExtSettings: o.Config})
}

func (r *Routing) ListGroups(ctx context.Context) ([]EgressGroup, error) {
	return []EgressGroup{}, nil
}

func (r *Routing) CreateGroup(ctx context.Context, in EgressGroupInput) (EgressGroup, error) {
	return EgressGroup{}, errRoutingTODO
}

func (r *Routing) UpdateGroup(ctx context.Context, id int64, in EgressGroupInput) (EgressGroup, error) {
	return EgressGroup{}, errRoutingTODO
}

// DeleteGroup deletes group id: *RoutingInUseError while a rule names it.
func (r *Routing) DeleteGroup(ctx context.Context, id int64) error {
	return errRoutingTODO
}

// ListProfiles are the profiles with their rules in order and their nodes.
func (r *Routing) ListProfiles(ctx context.Context) ([]RoutingProfile, error) {
	return []RoutingProfile{}, nil
}

func (r *Routing) GetProfile(ctx context.Context, id int64) (RoutingProfile, error) {
	return RoutingProfile{}, errRoutingTODO
}

func (r *Routing) CreateProfile(ctx context.Context, in RoutingProfileInput) (RoutingProfile, error) {
	return RoutingProfile{}, errRoutingTODO
}

func (r *Routing) UpdateProfile(ctx context.Context, id int64, in RoutingProfileInput) (RoutingProfile, error) {
	return RoutingProfile{}, errRoutingTODO
}

// DeleteProfile deletes profile id with its rules: *RoutingInUseError while a node runs it.
func (r *Routing) DeleteProfile(ctx context.Context, id int64) error {
	return errRoutingTODO
}

// CreateRule adds a rule at the end of profile id's.
func (r *Routing) CreateRule(ctx context.Context, profileID int64, in RoutingRuleInput) (RoutingRule, error) {
	return RoutingRule{}, errRoutingTODO
}

// UpdateRule replaces rule ruleID of profile profileID; ErrNotFound when the profile has no
// such rule.
func (r *Routing) UpdateRule(ctx context.Context, profileID, ruleID int64, in RoutingRuleInput) (RoutingRule, error) {
	return RoutingRule{}, errRoutingTODO
}

func (r *Routing) DeleteRule(ctx context.Context, profileID, ruleID int64) error {
	return errRoutingTODO
}

// NodeProfiles are the profiles node id runs, in order.
func (r *Routing) NodeProfiles(ctx context.Context, nodeID int64) ([]NodeProfile, error) {
	return []NodeProfile{}, nil
}

// SetNodeProfiles makes ps the profiles node id runs, in that order.
func (r *Routing) SetNodeProfiles(ctx context.Context, nodeID int64, ps []NodeProfile) ([]NodeProfile, error) {
	return nil, errRoutingTODO
}

// EvaluateRoute follows a connection through node id's rules as the node orders them
// (StagePrivate to StageDefault) and says where it leaves. A rule whose geo base the panel
// does not hold is StepUnknownGeo, and the test goes on past it.
func (r *Routing) EvaluateRoute(ctx context.Context, nodeID int64, in RouteTestInput) (RouteTestResult, error) {
	return RouteTestResult{}, errRoutingTODO
}

// LoadNodeRouting reads the server's routing of node id (NodeRouting).
func LoadNodeRouting(ctx context.Context, q *db.Queries, nodeID int64) (NodeRouting, error) {
	return NodeRouting{}, nil
}

// RoutingExits are the nodes each node sends traffic out through by the server's routing:
// source → exits, through the enabled rules of its enabled profiles that name a node and
// the node members of the enabled groups those rules name. Disabled nodes are left in: the
// cascade (NewCascade) judges which are on.
func RoutingExits(ctx context.Context, q *db.Queries) (map[int64][]int64, error) {
	return map[int64][]int64{}, nil
}

// RoutingRefsToNode is what in the routing names node id: rules with it as their target and
// groups with it as a member. Its own assignments of profiles are not refs: they go with it.
func RoutingRefsToNode(ctx context.Context, q *db.Queries, nodeID int64) ([]RoutingRef, error) {
	return []RoutingRef{}, nil
}
