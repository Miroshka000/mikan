package api

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/proto"
)

// What an inbound's page does besides the list and the changes: the presets and the schema
// of the form, a template's check on the node, a copy, the way out of many inbounds at once.

type validateInboundInput struct {
	Body struct {
		NodeID    int64  `json:"node_id,omitempty" minimum:"1"`
		InboundID int64  `json:"inbound_id,omitempty" minimum:"1" doc:"Подключение, чей шаблон проверяется: скрытые от читателя секреты (<hidden>) берутся из него"`
		Config    string `json:"config" maxLength:"65536"`
		Port      string `json:"port,omitempty" pattern:"^[0-9]{1,5}(-[0-9]{1,5})?$"`
	}
}

type validateInboundOutput struct {
	Body struct {
		Type    string `json:"type"`
		Network string `json:"network"`
	}
}

type presetsOutput struct{ Body []presets.Info }
type schemaOutput struct{ Body []proto.ProtocolSchema }

func (h *handlers) listPresets(context.Context, *struct{}) (*presetsOutput, error) {
	return &presetsOutput{Body: presets.All}, nil
}

func (h *handlers) listInboundSchema(context.Context, *struct{}) (*schemaOutput, error) {
	return &schemaOutput{Body: proto.Schema()}, nil
}

func (h *handlers) validateInbound(ctx context.Context, in *validateInboundInput) (*validateInboundOutput, error) {
	port := in.Body.Port
	if port == "" {
		port = "443"
	}
	node, err := h.nodeOf(ctx, in.Body.NodeID)
	if err != nil {
		return nil, err
	}
	config, err := h.restoreSecrets(ctx, in.Body.InboundID, in.Body.Config)
	if err != nil {
		return nil, err
	}
	t, err := h.d.Inbounds.CheckTemplate(ctx, node, config, port)
	if err != nil {
		return nil, configError(err)
	}
	out := &validateInboundOutput{}
	out.Body.Type, out.Body.Network = t.Type(), t.Network()
	return out, nil
}

type copyInboundInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		NodeID     int64  `json:"node_id,omitempty" minimum:"1" doc:"Нода копии; по умолчанию — та же"`
		Port       string `json:"port,omitempty" pattern:"^[0-9]{1,5}(-[0-9]{1,5})?$" doc:"Порт копии; пусто — тот же, а если он занят — первый свободный"`
		Dest       string `json:"dest,omitempty" maxLength:"255" doc:"REALITY: другой сайт маскировки, host:port; пусто — тот же"`
		ServerName string `json:"server_name,omitempty" maxLength:"253" doc:"SNI для dest, если это IP"`
	}
}

type setExitsInput struct {
	Body struct {
		IDs        []int64 `json:"ids" minItems:"1" maxItems:"500" doc:"Подключения, каждое один раз"`
		Outbound   string  `json:"outbound" enum:"direct,warp,node" doc:"Выход в интернет: напрямую, через WARP своей ноды или через другую ноду"`
		ExitNodeID int64   `json:"exit_node_id,omitempty" minimum:"1" doc:"Для outbound=node: через какую ноду"`
	}
}

// setInboundExits sends several inbounds out the same way at once; one that cannot (it is
// on the exit node itself, its chain would loop) stops all of them and is named.
func (h *handlers) setInboundExits(ctx context.Context, in *setExitsInput) (*inboundsOutput, error) {
	b := in.Body
	if err := eachOnce("body.ids", b.IDs); err != nil {
		return nil, err
	}
	if b.Outbound == "node" && b.ExitNodeID == 0 {
		return nil, cascadeError(domain.ErrNotFound, "exit_node_id")
	}
	rows, err := h.d.Inbounds.SetExits(ctx, b.IDs, b.Outbound, b.ExitNodeID)
	var conflict *domain.ExitConflictError
	switch {
	case errors.As(err, &conflict):
		e := cascadeError(conflict.Err, "exit_node_id")
		var se *huma.ErrorModel
		if errors.As(e, &se) && len(se.Errors) > 0 {
			se.Errors[0].Value = conflict.Inbound
		}
		return nil, e
	case err != nil:
		return nil, inboundError(err, false)
	}
	last, err := h.lastAuto(ctx)
	if err != nil {
		return nil, err
	}
	clashes, err := h.sniClashes(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := &inboundsOutput{Body: make([]InboundView, 0, len(rows))}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		v := h.viewInbound(ctx, row, last)
		v.SNIClash = clashes[row.ID]
		out.Body = append(out.Body, v)
		names = append(names, row.Name)
	}
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "inbound.outbound_bulk", "inbound", "", map[string]any{"inbounds": names, "outbound": b.Outbound, "exit_node_id": b.ExitNodeID})
	return out, nil
}

// copyInbound makes a new inbound from a set-up one: the same settings with keys of its own.
func (h *handlers) copyInbound(ctx context.Context, in *copyInboundInput) (*inboundOutput, error) {
	b := in.Body
	row, err := h.d.Inbounds.Copy(ctx, in.ID, domain.CopyInbound{NodeID: b.NodeID, Port: b.Port, Dest: b.Dest, ServerName: b.ServerName})
	if err != nil {
		return nil, inboundError(err, b.Dest != "")
	}
	v := h.viewInbound(ctx, row, nil)
	h.withSNIClash(ctx, &v)
	h.d.Changes.SlotsChanged()
	if row.PoolID.Valid {
		h.d.Changes.PoliciesChanged()
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "inbound.copy", "inbound", row.Name, map[string]any{"from": in.ID, "node_id": row.NodeID, "port": row.Port})
	return &inboundOutput{Body: v}, nil
}
