package api

import (
	"context"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

// A node's life past its own fields: its place in the subscriptions, its default inbounds, its
// deletion once nothing needs it, and what the panel tells and forgets when nodes change.

type orderNodesInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"1000" doc:"Все ноды панели, каждая один раз. Их серверы встают в подписках блоками в этом порядке, серверы одной ноды — как шли"`
	}
}

// orderNodes sets the order of the nodes, and their servers go with them in the
// subscriptions, a node's as they were: the list must be every node once, so a stale page of
// the admin cannot silently drop or duplicate one.
func (h *handlers) orderNodes(ctx context.Context, in *orderNodesInput) (*struct{}, error) {
	ids := in.Body.IDs
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockSubOrder(ctx); err != nil {
			return err
		}
		nodes, err := q.ListNodes(ctx)
		if err != nil {
			return err
		}
		have := make([]int64, len(nodes))
		for i, n := range nodes {
			have[i] = n.ID
		}
		if err := setOrder(ids, have, "node_order_mismatch", func(id, place int64) error {
			return q.SetNodeSort(ctx, db.SetNodeSortParams{Sort: place, ID: id})
		}); err != nil {
			return err
		}
		rows, err := q.ListHostsInOrder(ctx)
		if err != nil {
			return err
		}
		return moveServers(ctx, q, rows, ids)
	})
	if err != nil {
		return nil, err
	}
	// The subscription's server list is built again from the new order.
	h.nodesChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node.order", "node", "", map[string]any{"ids": ids})
	return nil, nil
}

// nodeDefaults creates the default inbounds a node lacks (create) and removes the ones no
// tariff holds (clear). What each one did is told and audited before its error, if any,
// comes back: SeedDefaults keeps the inbounds it made before one failed.
func (h *handlers) nodeDefaults(ctx context.Context, nodeID int64, create, clear bool) error {
	admin, node := sessionOf(ctx).AdminID, strconv.FormatInt(nodeID, 10)
	if create {
		created, err := h.d.Inbounds.SeedDefaults(ctx, nodeID)
		if len(created) > 0 {
			h.d.Changes.SlotsChanged()
			h.audit(ctx, admin, "node.seed_defaults", "node", node, map[string]any{"count": len(created)})
		}
		if err != nil {
			return inboundError(err, false)
		}
	}
	if !clear {
		return nil
	}
	removed, err := h.d.Inbounds.ClearDefaultInbounds(ctx, nodeID)
	if removed > 0 {
		h.d.Changes.SlotsChanged()
		h.audit(ctx, admin, "node.clear_defaults", "node", node, map[string]any{"count": removed})
	}
	if err != nil {
		return inboundError(err, false)
	}
	return nil
}

type seedNodeDefaultsOutput struct {
	Body struct {
		Node    NodeInfo      `json:"node"`
		Created []InboundView `json:"created"`
	}
}

func (h *handlers) seedNodeDefaults(ctx context.Context, in *nodeIDInput) (*seedNodeDefaultsOutput, error) {
	n, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	created, err := h.d.Inbounds.SeedDefaults(ctx, n.ID)
	if len(created) > 0 {
		h.nodesChanged()
		h.d.Changes.SlotsChanged()
		h.audit(ctx, sessionOf(ctx).AdminID, "node.seed_defaults", "node", strconv.FormatInt(n.ID, 10), map[string]any{"count": len(created)})
	}
	if err != nil {
		return nil, inboundError(err, false)
	}
	info, err := h.nodeInfo(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	out := &seedNodeDefaultsOutput{}
	out.Body.Node = info.Body
	out.Body.Created = make([]InboundView, 0, len(created))
	for _, r := range created {
		out.Body.Created = append(out.Body.Created, h.viewInbound(ctx, r, nil))
	}
	return out, nil
}

// dropNodeInbounds takes the inbounds of node id, which go with the node, out of the server
// routing's rules that name them (domain.DropRoutingInbounds).
func (h *handlers) dropNodeInbounds(ctx context.Context, q *db.Queries, id int64) error {
	ins, err := q.ListNodeInbounds(ctx, id)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(ins))
	for _, in := range ins {
		ids = append(ids, in.ID)
	}
	_, err = domain.DropRoutingInbounds(ctx, q, ids, h.d.Now().Unix())
	return err
}

// nodeUnused refuses to delete the node the bot goes to Telegram through: it would lose
// its way there. What else leaves through the node moves on first (domain.MoveExits).
func (h *handlers) nodeUnused(ctx context.Context, q *db.Queries, id int64) error {
	route, _, err := settings.Get[tgate.Route](ctx, settings.New(q), tgate.KeyRoute)
	if err != nil {
		return err
	}
	if route.Mode == tgate.RouteNode && route.NodeID == id {
		return huma.Error409Conflict("node_in_use", &huma.ErrorDetail{Location: "path.id", Message: "node_in_use_telegram"})
	}
	return serversLeft(ctx, q, id, 0)
}

// routingUnused refuses to delete a node the server's routing names, as a rule's target or a
// group's member: the answer names them, as for anything else the routing still uses.
func routingUnused(ctx context.Context, q *db.Queries, id int64) error {
	refs, err := domain.RoutingRefsToNode(ctx, q, id)
	if err != nil || len(refs) == 0 {
		return err
	}
	return routingInUse(refs)
}

// serversLeft refuses a deletion (of node nodeID, or of inbound inboundID) that would leave a
// tariff of chosen servers with none: its users would have nothing to connect to. The answer
// names the tariffs, to choose other servers for first.
func serversLeft(ctx context.Context, q *db.Queries, nodeID, inboundID int64) error {
	rows, err := q.TariffsLeftWithoutServers(ctx, db.TariffsLeftWithoutServersParams{NodeID: nodeID, InboundID: inboundID})
	if err != nil || len(rows) == 0 {
		return err
	}
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return huma.Error409Conflict("tariff_servers", &huma.ErrorDetail{Location: "path.id", Message: "tariff_servers", Value: strings.Join(names, ", ")})
}

type deleteNodeInput struct {
	ID     int64 `path:"id" minimum:"1"`
	Detach bool  `query:"detach" doc:"Удалить и ноду, которую называет маршрутизация сервера: она уходит из групп выхода, а правила, где она выход, ведут в reject, включённые и выключенные как были. Группа, где она была последней, остаётся без участников, и её правила на нодах тоже отклоняют трафик. Без detach такая нода не удаляется: 409 routing_in_use"`
}

func (h *handlers) deleteNode(ctx context.Context, in *deleteNodeInput) (*struct{}, error) {
	n, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if n.Address == "" {
		return nil, huma.Error409Conflict("local_node")
	}
	var moved []domain.MovedExit
	var dropped []domain.RoutingRef
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		moved, dropped, err = h.deleteNodeOn(ctx, q, n.ID, in.Detach)
		return err
	})
	if err != nil {
		return nil, err
	}
	if h.d.Nodes != nil {
		// Best effort: an unreachable node keeps serving until it is reinstalled.
		if err := h.d.Nodes.Retire(ctx, n.ID); err != nil {
			h.d.Log.Warn("retire node", "node", n.ID, "err", err)
		}
		h.d.Nodes.NodesChanged()
	}
	// The row is gone: its certificates and private keys go from disk too, and no node
	// that gets this id later (see forgetNode) inherits them.
	h.forgetNode(n.ID)
	h.d.Changes.SlotsChanged()
	details := map[string]any{"name": n.Name, "exits_moved": moved}
	if len(dropped) > 0 {
		details["routing_dropped"] = dropped
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node.delete", "node", strconv.FormatInt(n.ID, 10), details)
	return nil, nil
}

// deleteNodeOn deletes node id on q's transaction once nothing needs it; it returns the exits
// it moved off the node and, with detach, what of the server's routing it took the node out of.
func (h *handlers) deleteNodeOn(ctx context.Context, q *db.Queries, id int64, detach bool) ([]domain.MovedExit, []domain.RoutingRef, error) {
	// The server's routing does not move on by itself: its rules and groups that name the
	// node go first, by the admin's hand, before anything here changes. Detach is that hand:
	// the admin saw what names the node (the refusal below) and asked to take it out.
	var dropped []domain.RoutingRef
	if detach {
		var err error
		if dropped, err = domain.DropRoutingNode(ctx, q, id, h.d.Now().Unix()); err != nil {
			return nil, nil, err
		}
	}
	if err := routingUnused(ctx, q, id); err != nil {
		return nil, nil, err
	}
	// What went out through the node goes through another one, or straight out: the
	// cascade does not keep the node from going.
	moved, err := domain.MoveExits(ctx, q, id, h.d.Now(), h.hostOf)
	if err != nil {
		return nil, nil, err
	}
	if err := h.nodeUnused(ctx, q, id); err != nil {
		return nil, nil, err
	}
	if err := h.dropNodeInbounds(ctx, q, id); err != nil {
		return nil, nil, err
	}
	if err := q.DeleteNode(ctx, id); err != nil {
		return nil, nil, err
	}
	if err := forgetBotRoute(ctx, q, id); err != nil {
		return nil, nil, err
	}
	return moved, dropped, q.DeleteNodeStateOf(ctx, strconv.FormatInt(id, 10))
}

// forgetBotRoute takes node id out of the bot's route, which may still name it from when the
// bot went through it: the admin panel would offer a node that is gone.
func forgetBotRoute(ctx context.Context, q *db.Queries, id int64) error {
	set := settings.New(q)
	route, ok, err := settings.Get[tgate.Route](ctx, set, tgate.KeyRoute)
	if err != nil || !ok || route.NodeID != id {
		return err
	}
	route.NodeID = 0
	return settings.Set(ctx, set, tgate.KeyRoute, route)
}

// followNodeDomain lets the inbounds and the relay that show node n's own site follow its
// domain, formerly from (domain.FollowNodeDomain). The node's change is stored already, so an
// inbound that could not follow is logged rather than refused: its site fails the tuner's
// checks, which then moves it.
func (h *handlers) followNodeDomain(ctx context.Context, n db.Node, from string) {
	changed, err := h.d.Inbounds.FollowNodeDomain(ctx, n, from)
	if err != nil {
		h.d.Log.Warn("node domain: the node's own site not followed", "node", n.ID, "err", err)
	}
	for _, in := range changed {
		h.d.Log.Info("node domain: an inbound follows the node's own site", "node", n.ID, "inbound", in.Name, "domain", n.Domain)
	}
}

// nodesChanged tells the node syncer to look at the nodes again; the panel may run
// without nodes (tests, development).
func (h *handlers) nodesChanged() {
	if h.d.Nodes != nil {
		h.d.Nodes.NodesChanged()
	}
	// A new node, address or domain gets its public certificate now, not at the next round.
	if h.d.WakeNodeCerts != nil {
		h.d.WakeNodeCerts()
	}
	// And the scanner lists spare a node given by name once its name is looked up: now.
	if h.d.IngressLists != nil {
		h.d.IngressLists.NodesChanged()
	}
}

// forgetNode drops the certificates and keys the panel keeps for a node id: the admin's
// own certificate and the node's self-signed pair. PostgreSQL does not hand an id out
// twice, but files may outlive their row (a restored older backup winds the ids back, a
// SQLite panel reused them), so a new node also clears what its id left behind.
func (h *handlers) forgetNode(id int64) {
	if h.d.ForgetNode == nil {
		return
	}
	if err := h.d.ForgetNode(id); err != nil {
		h.d.Log.Warn("remove node certificates", "node", id, "err", err)
	}
}
