package api

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

const maxBulkRestartParallel = 5

type bulkNodesInput struct {
	Body struct {
		IDs    []int64 `json:"ids" minItems:"1" maxItems:"1000" doc:"Ноды по id"`
		Action string  `json:"action" enum:"disable,enable,restart" doc:"disable — выключить, enable — включить, restart — перезапустить контейнеры"`
	}
}

// BulkNodeResult reports the outcome of a bulk action for one node id.
type BulkNodeResult struct {
	NodeID int64  `json:"node_id"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

type bulkNodesOutput struct {
	Body struct {
		Affected int              `json:"affected"`
		Failed   int              `json:"failed"`
		Results  []BulkNodeResult `json:"results"`
	}
}

func dedupeNodeIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (h *handlers) bulkNodes(ctx context.Context, in *bulkNodesInput) (*bulkNodesOutput, error) {
	ids := dedupeNodeIDs(in.Body.IDs)
	action := in.Body.Action
	var results []BulkNodeResult
	var err error
	if action == "restart" {
		results, err = h.bulkRestartNodes(ctx, ids)
	} else {
		results, err = h.bulkToggleNodes(ctx, ids, action == "enable")
	}
	if err != nil {
		return nil, err
	}
	out := &bulkNodesOutput{}
	out.Body.Results = results
	for _, r := range results {
		if r.OK {
			out.Body.Affected++
		} else {
			out.Body.Failed++
		}
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node.bulk_"+action, "node", "", map[string]any{
		"ids":      ids,
		"affected": out.Body.Affected,
		"failed":   out.Body.Failed,
	})
	return out, nil
}

func (h *handlers) bulkToggleNodes(ctx context.Context, ids []int64, enable bool) ([]BulkNodeResult, error) {
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	exists := make(map[int64]struct{}, len(nodes))
	for _, n := range nodes {
		exists[n.ID] = struct{}{}
	}
	found := make([]int64, 0, len(ids))
	results := make([]BulkNodeResult, len(ids))
	for i, id := range ids {
		if _, ok := exists[id]; !ok {
			results[i] = BulkNodeResult{NodeID: id, Error: "not_found"}
			continue
		}
		found = append(found, id)
		results[i] = BulkNodeResult{NodeID: id, OK: true}
	}
	if len(found) == 0 {
		return results, nil
	}
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		_, err := q.SetNodesEnabled(ctx, db.SetNodesEnabledParams{
			Enabled:   domain.Flag(enable),
			UpdatedAt: h.d.Now().Unix(),
			Ids:       found,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	h.nodesChanged()
	h.d.Changes.SlotsChanged()
	return results, nil
}

func bulkRestartCode(err error) string {
	var ne *nodeapi.Error
	var se *nodeapi.StatusError
	switch {
	case errors.As(err, &ne):
		switch ne.Code {
		case nodeapi.CodeRestartPending:
			return "restart_pending"
		case nodeapi.CodeHostUnavailable:
			return "host_unavailable"
		}
	case errors.As(err, &se) && se.Status == http.StatusNotFound:
		return "node_too_old"
	}
	return "node_no_answer"
}

func (h *handlers) bulkRestartNodes(ctx context.Context, ids []int64) ([]BulkNodeResult, error) {
	if h.d.Nodes == nil {
		return nil, huma.Error409Conflict("nodes_disabled")
	}
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]db.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	results := make([]BulkNodeResult, len(ids))
	sem := make(chan struct{}, maxBulkRestartParallel)
	var wg sync.WaitGroup
	for i, id := range ids {
		n, ok := byID[id]
		if !ok {
			results[i] = BulkNodeResult{NodeID: id, Error: "not_found"}
			continue
		}
		if n.Address == "" {
			results[i] = BulkNodeResult{NodeID: id, Error: "local_node_restart"}
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, node db.Node) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, rerr := h.d.Nodes.HostRestart(ctx, node.ID); rerr != nil {
				h.d.Log.Warn("node bulk restart", "node", node.ID, "err", rerr)
				results[idx] = BulkNodeResult{NodeID: node.ID, Error: bulkRestartCode(rerr)}
				return
			}
			results[idx] = BulkNodeResult{NodeID: node.ID, OK: true}
		}(i, n)
	}
	wg.Wait()
	return results, nil
}
