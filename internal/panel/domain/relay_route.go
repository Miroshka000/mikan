package domain

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/store/db"
)

// Where the traffic other nodes pass through a node's relay goes: first the node's transit
// rules, while the relay takes them (node_relays.rules), then the relay's route. Both are
// written first and judged after over the transit graph, on the chains through the node, before
// it and after it (transitGraph.checkThrough), on the caller's transaction, which a refusal
// rolls back: a relay made on the way sees the change it is made for.

// SetRelayRoute sends what other nodes pass through node id's relay, and its rules do not take,
// out by outbound: straight out ("direct"), through the node's WARP ("warp"), or on through
// node exit ("node"), refused as an exit of id's own users is when it is id, is not there or
// is off. The route to a node is written first, then exit gets its relay and id a key there:
// a new relay of exit thus takes its rules only when they keep the route (takeRules). A route
// the relay did not have is judged then over the transit graph, on the chains through id,
// before it and after it: a loop is ErrExitCycle and a chain too long ErrExitLong, the errors
// of an exit of id's users, whichever of their ways is refused. The way on from a relay is
// held a hop shorter than an exit of id's users (transitGraph.chain): the traffic came to id a
// hop before it at least. host tells what listens on exit's server, nil when nobody knows.
func SetRelayRoute(ctx context.Context, q *db.Queries, id int64, outbound string, exit int64, now time.Time, host HostLookup) error {
	if outbound != "node" {
		return q.SetNodeRelayRoute(ctx, db.SetNodeRelayRouteParams{Outbound: outbound, NodeID: id})
	}
	x, err := exitNode(ctx, q, id, exit)
	if err != nil {
		return err
	}
	was, err := q.GetNodeRelay(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := q.SetNodeRelayRoute(ctx, db.SetNodeRelayRouteParams{Outbound: "direct", ExitNodeID: sql.NullInt64{Int64: exit, Valid: true}, NodeID: id}); err != nil {
		return err
	}
	if err := relayFor(ctx, q, x, id, now, host); err != nil {
		return err
	}
	// The route the relay has adds no way on. The relay's form sends it with every save of its
	// site or port, which a chain taken before the hop into a relay was counted must not refuse.
	if was.ExitNodeID.Valid && was.ExitNodeID.Int64 == exit {
		return nil
	}
	g, err := loadTransit(ctx, q)
	if err != nil {
		return err
	}
	_, err = g.checkThrough(id)
	return err
}

// SetRelayRules says whether node id's relay takes the node's rules: its transit rules
// (TransitRule) take what other nodes pass through it before the relay's route does. Turned
// on, the switch is written first, and the chains through the relay, before it and after it,
// are judged after over the transit graph: a loop or a chain too long refuses it on field
// "rules", the way refused named "A → B" by the nodes' names. A rule's node that is off or has
// no relay does not: the node fails that rule closed. Turned off, or set as it is, it is never
// refused.
func SetRelayRules(ctx context.Context, q *db.Queries, id int64, on bool) error {
	r, err := q.GetNodeRelay(ctx, id)
	if err != nil {
		return notFound(err)
	}
	if (r.Rules != 0) == on {
		return nil
	}
	if err := q.SetNodeRelayRules(ctx, db.SetNodeRelayRulesParams{Rules: Flag(on), NodeID: id}); err != nil || !on {
		return err
	}
	g, err := loadTransit(ctx, q)
	if err != nil {
		return err
	}
	if e, err := g.checkThrough(id); err != nil {
		return chainErr(ctx, q, "rules", e, err)
	}
	return nil
}

// takeRules lets the new relay r take its node's rules unless a loop or too long a chain comes
// of it, on the chains through the relay, before it and after it, with the change it is made
// for written first (a route to it, another node's rule), which so keeps its way. A refusal
// leaves the switch off without a word: the relay is the panel's, and the page shows it.
func takeRules(ctx context.Context, q *db.Queries, r db.NodeRelay) (db.NodeRelay, error) {
	if err := q.SetNodeRelayRules(ctx, db.SetNodeRelayRulesParams{Rules: 1, NodeID: r.NodeID}); err != nil {
		return db.NodeRelay{}, err
	}
	g, err := loadTransit(ctx, q)
	if err != nil {
		return db.NodeRelay{}, err
	}
	if _, err := g.checkThrough(r.NodeID); err == nil {
		r.Rules = 1
		return r, nil
	}
	if err := q.SetNodeRelayRules(ctx, db.SetNodeRelayRulesParams{Rules: 0, NodeID: r.NodeID}); err != nil {
		return db.NodeRelay{}, err
	}
	return r, nil
}
