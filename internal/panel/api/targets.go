package api

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/targets"
	"mikan/internal/scan"
)

type checkTargetInput struct {
	NodeID int64 `query:"node_id" minimum:"0" doc:"Нода, чей это протокол: она проверяет сайт из своей сети, и только она пускает к своему сайту на loopback. 0 — проверяет панель"`
	Body   struct {
		Dest string `json:"dest" maxLength:"255" doc:"host:port"`
		SNI  string `json:"sni,omitempty" maxLength:"253" doc:"Имя для клиентов; по умолчанию — хост из dest"`
	}
}

type checkTargetOutput struct{ Body scan.Result }

type scanTargetsOutput struct {
	Body struct {
		IP        string        `json:"ip" doc:"Адрес сервера, вокруг которого искали"`
		Scanned   int           `json:"scanned"`
		SelfSteal *scan.Result  `json:"self_steal,omitempty" doc:"Свой домен ноды на её сайте: у ноды панели — сама панель, у удалённой — сайт ноды на loopback"`
		Results   []scan.Result `json:"results"`
	}
}

// scanning allows one neighbor scan at a time: it opens ~250 connections.
var scanning sync.Mutex

func (h *handlers) registerTargets() {
	huma.Register(h.api, huma.Operation{OperationID: "check-target", Method: http.MethodPost, Path: "/api/v1/inbounds/check-target", Summary: "Проверить сайт как цель REALITY", Tags: []string{"inbounds"}}, h.checkTarget)
	huma.Register(h.api, huma.Operation{OperationID: "scan-targets", Method: http.MethodPost, Path: "/api/v1/inbounds/scan-targets", Summary: "Подобрать цели REALITY рядом с сервером", Tags: []string{"inbounds"}}, h.scanTargets)
}

// targetDeps is what the shared checks need from the panel. A scan and a check of a node's
// protocol are the node's, when it can: the round trips are the ones REALITY will see, and
// the node's own site on loopback only the node reaches. A check with no node (0) the panel
// dials itself.
func (h *handlers) targetDeps(nodeID int64) targets.Deps {
	d := targets.Deps{Settings: h.d.Settings, Resolve: h.d.Resolve}
	if h.d.Nodes == nil {
		return d
	}
	d.ScanTargets = func(ctx context.Context, req nodeapi.TargetScanRequest) (nodeapi.TargetScan, error) {
		return h.d.Nodes.ScanTargets(ctx, nodeID, req)
	}
	if nodeID != 0 {
		d.CheckTarget = func(ctx context.Context, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error) {
			return h.d.Nodes.CheckTarget(ctx, nodeID, req)
		}
	}
	return d
}

func (h *handlers) checkTarget(ctx context.Context, in *checkTargetInput) (*checkTargetOutput, error) {
	if in.NodeID != 0 {
		if _, err := h.nodeOf(ctx, in.NodeID); err != nil {
			return nil, err
		}
	}
	r, err := h.targetDeps(in.NodeID).Check(ctx, in.Body.Dest, in.Body.SNI)
	switch {
	case errors.Is(err, targets.ErrBadDest):
		return nil, huma.Error422UnprocessableEntity("bad_dest", &huma.ErrorDetail{Location: "body.dest", Message: "dest_format"})
	case errors.Is(err, targets.ErrPrivateDest):
		return nil, huma.Error422UnprocessableEntity("bad_dest", &huma.ErrorDetail{Location: "body.dest", Message: "reality_dest_private"})
	case errors.Is(err, targets.ErrNodeTooOld):
		return nil, huma.Error409Conflict("node_too_old")
	case errors.Is(err, targets.ErrNodeNoAnswer):
		h.d.Log.Warn("target check", "node", in.NodeID, "err", err)
		return nil, huma.Error502BadGateway("node_no_answer")
	case err != nil:
		return nil, err
	}
	return &checkTargetOutput{Body: r}, nil
}

type scanTargetsInput struct {
	NodeID int64 `query:"node_id" default:"1" minimum:"1" doc:"Нода, рядом с которой искать; по умолчанию своя нода панели (у панели без своей ноды её нет: 409 no_local_node)"`
}

func (h *handlers) scanTargets(ctx context.Context, in *scanTargetsInput) (*scanTargetsOutput, error) {
	if !scanning.TryLock() {
		return nil, huma.Error409Conflict("scan_busy")
	}
	defer scanning.Unlock()
	node, err := h.nodeOf(ctx, in.NodeID)
	if err != nil {
		return nil, err
	}
	// The panel's own domain is offered once it has its Let's Encrypt certificate; a remote
	// node's own site once the panel gave it one (domain.OwnName), which the node checks.
	selfSteal := node.Address != "" || h.d.Cert != nil && h.d.Cert().Kind == "acme"
	found, err := h.targetDeps(node.ID).Scan(ctx, targets.ScanRequest{Node: node, SelfSteal: selfSteal})
	var noIP *targets.NoIPError
	if errors.As(err, &noIP) {
		return nil, refusal("scan_no_ip")
	} else if err != nil {
		return nil, err
	}
	out := &scanTargetsOutput{}
	out.Body.IP, out.Body.Scanned, out.Body.SelfSteal, out.Body.Results = found.IP, found.Scanned, found.SelfSteal, found.Results
	return out, nil
}
