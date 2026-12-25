package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/geo"
	"mikan/internal/panel/store/db"
)

// The server's routing (WF-4): external proxies, groups of ways out, profiles of rules, the
// profiles of each node, the route test and the geo bases. The operations, paths and bodies
// below are what the web's types are generated from. domain.Routing checks every change whole
// and refuses it with a *domain.RoutingError (422) or a *domain.RoutingInUseError (409); what
// it saves reaches the nodes with their next state. The node's side of the handlers is in
// server_routing_node.go, the geo bases' in server_routing_geo.go.

type routingIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type routingRuleIDInput struct {
	ID     int64 `path:"id" minimum:"1" doc:"Профиль"`
	RuleID int64 `path:"rule_id" minimum:"1"`
}

type routingOutboundsOutput struct{ Body []domain.EgressOutbound }
type routingOutboundOutput struct{ Body domain.EgressOutbound }
type routingOutboundCreateInput struct{ Body domain.EgressOutboundInput }
type routingOutboundUpdateInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body domain.EgressOutboundInput
}

type routingGroupsOutput struct{ Body []domain.EgressGroup }
type routingGroupOutput struct{ Body domain.EgressGroup }
type routingGroupCreateInput struct{ Body domain.EgressGroupInput }
type routingGroupUpdateInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body domain.EgressGroupInput
}

type routingProfilesOutput struct{ Body []domain.RoutingProfile }
type routingProfileOutput struct{ Body domain.RoutingProfile }
type routingProfileCreateInput struct{ Body domain.RoutingProfileInput }
type routingProfileUpdateInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body domain.RoutingProfileInput
}

type routingRuleOutput struct{ Body domain.RoutingRule }
type routingRuleCreateInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"Профиль"`
	Body domain.RoutingRuleInput
}
type routingRuleUpdateInput struct {
	ID     int64 `path:"id" minimum:"1" doc:"Профиль"`
	RuleID int64 `path:"rule_id" minimum:"1"`
	Body   domain.RoutingRuleInput
}
type routingRuleOrderInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"Профиль"`
	Body struct {
		IDs []int64 `json:"ids" maxItems:"256" doc:"Все правила профиля в новом порядке"`
	}
}

// RoutingWarning is what the panel sees wrong with a node's routing besides what the node
// itself reports (NodeRoutingView.Status.Skipped).
type RoutingWarning struct {
	Code string `json:"code" enum:"node_outdated,node_offline,geo_pending,xhttp_outdated" doc:"node_outdated — версия ноды не знает серверный роутинг; node_offline — нода не отвечает; geo_pending — на ноде ещё нет нужной geo-базы; xhttp_outdated — версия ноды не знает внешние прокси на XHTTP и пропускает их"`
	Kind string `json:"kind,omitempty" enum:"geosite,geoip" doc:"geo_pending: какой базы нет"`
}

// NodeRoutingView is the routing of one node: its profiles in order, how the node applied
// them by its last answer, and what the panel sees wrong.
type NodeRoutingView struct {
	Profiles []domain.NodeProfile   `json:"profiles" doc:"Профили ноды по порядку: правила идут профиль за профилем"`
	Status   *nodeapi.RoutingStatus `json:"status,omitempty" doc:"Как роутинг применился на ноде, по её последнему ответу; нет — нода не ответила или старше роутинга"`
	Warnings []RoutingWarning       `json:"warnings"`
}

type nodeRoutingOutput struct{ Body NodeRoutingView }
type nodeRoutingPutInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Profiles []domain.NodeProfile `json:"profiles" maxItems:"16" doc:"Профили ноды в нужном порядке; пустой список снимает все"`
	}
}

type nodeRoutingProbeInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Target string `json:"target" pattern:"^(NODE|EXT|GRP)-[1-9][0-9]{0,18}$" doc:"EXT-<id> — внешний прокси (проверяется с этой ноды, даже если её правила его не используют); GRP-<id> и NODE-<id> — группа и нода выхода, которые уже есть в конфиге ноды"`
	}
}
type nodeRoutingProbeOutput struct{ Body ProbeView }

type nodeRoutingTestInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body domain.RouteTestInput
}
type nodeRoutingTestOutput struct{ Body domain.RouteTestResult }

type routingGeoOutput struct{ Body geo.GeoStatus }
type routingGeoUpdateInput struct{ Body geo.GeoConfig }
type routingGeoRefreshInput struct {
	Body struct {
		Kinds []string `json:"kinds,omitempty" maxItems:"2" doc:"geosite, geoip; пусто — обе"`
	}
}
type routingGeoNamesInput struct {
	Kind string `query:"kind" enum:"geosite,geoip" required:"true"`
}
type routingGeoNamesOutput struct {
	Body struct {
		Names []string `json:"names" doc:"Категории geosite или коды geoip загруженной базы, по алфавиту"`
	}
}

func (h *handlers) registerServerRouting() {
	tags := []string{"routing"}
	// What changes the routing is the admin's in a session: a key would set where users'
	// traffic goes and which proxies carry it. The probe and the test change nothing.
	reg := func(op huma.Operation) huma.Operation {
		op.Tags = tags
		if op.Method != http.MethodGet && op.OperationID != "probe-node-routing" && op.OperationID != "test-node-routing" {
			op.Metadata, op.Extensions = sessionOnly, sessionOnlyExt
		}
		return op
	}
	huma.Register(h.api, reg(huma.Operation{OperationID: "list-routing-outbounds", Method: http.MethodGet, Path: "/api/v1/routing/outbounds", Summary: "Внешние прокси серверного роутинга"}), h.listRoutingOutbounds)
	huma.Register(h.api, reg(huma.Operation{OperationID: "create-routing-outbound", Method: http.MethodPost, Path: "/api/v1/routing/outbounds", Summary: "Добавить внешний прокси", DefaultStatus: http.StatusCreated}), h.createRoutingOutbound)
	huma.Register(h.api, reg(huma.Operation{OperationID: "update-routing-outbound", Method: http.MethodPatch, Path: "/api/v1/routing/outbounds/{id}", Summary: "Изменить внешний прокси"}), h.updateRoutingOutbound)
	huma.Register(h.api, reg(huma.Operation{OperationID: "delete-routing-outbound", Method: http.MethodDelete, Path: "/api/v1/routing/outbounds/{id}", Summary: "Удалить внешний прокси", DefaultStatus: http.StatusNoContent}), h.deleteRoutingOutbound)

	huma.Register(h.api, reg(huma.Operation{OperationID: "list-routing-groups", Method: http.MethodGet, Path: "/api/v1/routing/groups", Summary: "Группы выхода"}), h.listRoutingGroups)
	huma.Register(h.api, reg(huma.Operation{OperationID: "create-routing-group", Method: http.MethodPost, Path: "/api/v1/routing/groups", Summary: "Добавить группу выхода", DefaultStatus: http.StatusCreated}), h.createRoutingGroup)
	huma.Register(h.api, reg(huma.Operation{OperationID: "update-routing-group", Method: http.MethodPatch, Path: "/api/v1/routing/groups/{id}", Summary: "Изменить группу выхода"}), h.updateRoutingGroup)
	huma.Register(h.api, reg(huma.Operation{OperationID: "delete-routing-group", Method: http.MethodDelete, Path: "/api/v1/routing/groups/{id}", Summary: "Удалить группу выхода", DefaultStatus: http.StatusNoContent}), h.deleteRoutingGroup)

	huma.Register(h.api, reg(huma.Operation{OperationID: "list-routing-profiles", Method: http.MethodGet, Path: "/api/v1/routing/profiles", Summary: "Профили правил с правилами и нодами"}), h.listRoutingProfiles)
	huma.Register(h.api, reg(huma.Operation{OperationID: "create-routing-profile", Method: http.MethodPost, Path: "/api/v1/routing/profiles", Summary: "Добавить профиль правил", DefaultStatus: http.StatusCreated}), h.createRoutingProfile)
	huma.Register(h.api, reg(huma.Operation{OperationID: "update-routing-profile", Method: http.MethodPatch, Path: "/api/v1/routing/profiles/{id}", Summary: "Переименовать профиль правил"}), h.updateRoutingProfile)
	huma.Register(h.api, reg(huma.Operation{OperationID: "delete-routing-profile", Method: http.MethodDelete, Path: "/api/v1/routing/profiles/{id}", Summary: "Удалить профиль правил", DefaultStatus: http.StatusNoContent}), h.deleteRoutingProfile)

	huma.Register(h.api, reg(huma.Operation{OperationID: "create-routing-rule", Method: http.MethodPost, Path: "/api/v1/routing/profiles/{id}/rules", Summary: "Добавить правило в конец профиля", DefaultStatus: http.StatusCreated}), h.createRoutingRule)
	huma.Register(h.api, reg(huma.Operation{OperationID: "update-routing-rule", Method: http.MethodPatch, Path: "/api/v1/routing/profiles/{id}/rules/{rule_id}", Summary: "Изменить правило"}), h.updateRoutingRule)
	huma.Register(h.api, reg(huma.Operation{OperationID: "delete-routing-rule", Method: http.MethodDelete, Path: "/api/v1/routing/profiles/{id}/rules/{rule_id}", Summary: "Удалить правило", DefaultStatus: http.StatusNoContent}), h.deleteRoutingRule)
	huma.Register(h.api, reg(huma.Operation{OperationID: "order-routing-rules", Method: http.MethodPut, Path: "/api/v1/routing/profiles/{id}/rules/order", Summary: "Порядок правил профиля", DefaultStatus: http.StatusNoContent}), h.orderRoutingRules)

	huma.Register(h.api, reg(huma.Operation{OperationID: "get-node-routing", Method: http.MethodGet, Path: "/api/v1/nodes/{id}/routing", Summary: "Профили роутинга ноды и как они применились"}), h.getNodeRouting)
	huma.Register(h.api, reg(huma.Operation{OperationID: "put-node-routing", Method: http.MethodPut, Path: "/api/v1/nodes/{id}/routing", Summary: "Назначить ноде профили роутинга"}), h.putNodeRouting)
	huma.Register(h.api, reg(huma.Operation{OperationID: "probe-node-routing", Method: http.MethodPost, Path: "/api/v1/nodes/{id}/routing/probe", Summary: "Проверить выход роутинга с ноды: IP и задержка"}), h.probeNodeRouting)
	huma.Register(h.api, reg(huma.Operation{OperationID: "test-node-routing", Method: http.MethodPost, Path: "/api/v1/nodes/{id}/routing/test", Summary: "Тест маршрута: какое правило сработает и куда уйдёт трафик"}), h.testNodeRouting)

	huma.Register(h.api, reg(huma.Operation{OperationID: "get-routing-geo", Method: http.MethodGet, Path: "/api/v1/routing/geo", Summary: "Geo-базы роутинга на панели"}), h.getRoutingGeo)
	huma.Register(h.api, reg(huma.Operation{OperationID: "update-routing-geo", Method: http.MethodPatch, Path: "/api/v1/routing/geo", Summary: "Откуда брать geo-базы и обновлять ли их сами"}), h.updateRoutingGeo)
	huma.Register(h.api, reg(huma.Operation{OperationID: "refresh-routing-geo", Method: http.MethodPost, Path: "/api/v1/routing/geo/refresh", Summary: "Скачать geo-базы сейчас"}), h.refreshRoutingGeo)
	huma.Register(h.api, reg(huma.Operation{OperationID: "list-routing-geo-names", Method: http.MethodGet, Path: "/api/v1/routing/geo/names", Summary: "Категории geosite или коды geoip загруженной базы"}), h.listRoutingGeoNames)
}

// routingError is the API's answer to what the routing refused: the field's 422, the 409 that
// names what still uses the thing, the 404 of what is not there.
func routingError(err error) error {
	var bad *domain.RoutingError
	var inUse *domain.RoutingInUseError
	switch {
	case errors.As(err, &bad):
		if bad.Value == nil {
			return fieldErr("body."+bad.Field, bad.Code)
		}
		return fieldErrValue("body."+bad.Field, bad.Code, bad.Value)
	case errors.As(err, &inUse):
		return routingInUse(inUse.Refs)
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		return huma.Error404NotFound("not_found")
	}
	return err
}

// routingInUse refuses to delete what the routing still names. The page lists the refs from
// the details: routing_ref_rule, routing_ref_group or routing_ref_node, the name as the value.
func routingInUse(refs []domain.RoutingRef) error {
	details := make([]error, 0, len(refs))
	for _, r := range refs {
		details = append(details, &huma.ErrorDetail{Location: "path.id", Message: "routing_ref_" + r.Kind, Value: r.Name})
	}
	return huma.Error409Conflict("routing_in_use", details...)
}

// routingChanged has the nodes take their state anew and writes the change to the journal:
// ids, names and kinds, never a proxy's secret or its settings.
func (h *handlers) routingChanged(ctx context.Context, action, targetType string, id int64, details any) {
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, action, targetType, strconv.FormatInt(id, 10), details)
}

func (h *handlers) listRoutingOutbounds(ctx context.Context, _ *struct{}) (*routingOutboundsOutput, error) {
	list, err := h.d.Routing.ListOutbounds(ctx)
	if err != nil {
		return nil, err
	}
	return &routingOutboundsOutput{Body: list}, nil
}

func (h *handlers) createRoutingOutbound(ctx context.Context, in *routingOutboundCreateInput) (*routingOutboundOutput, error) {
	o, err := h.d.Routing.CreateOutbound(ctx, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.outbound.create", "routing_outbound", o.ID, outboundAudit(o, in.Body))
	return &routingOutboundOutput{Body: o}, nil
}

func (h *handlers) updateRoutingOutbound(ctx context.Context, in *routingOutboundUpdateInput) (*routingOutboundOutput, error) {
	o, err := h.d.Routing.UpdateOutbound(ctx, in.ID, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.outbound.update", "routing_outbound", o.ID, outboundAudit(o, in.Body))
	return &routingOutboundOutput{Body: o}, nil
}

// outboundAudit is what the journal keeps of a saved external proxy: its name and type, and
// whether its secret was set anew or dropped, never the secret.
func outboundAudit(o domain.EgressOutbound, in domain.EgressOutboundInput) map[string]any {
	d := map[string]any{"name": o.Name, "type": o.Type, "enabled": o.Enabled}
	switch {
	case in.ClearSecret:
		d["secret"] = "cleared"
	case in.Secret != "":
		d["secret"] = "set"
	}
	return d
}

func (h *handlers) deleteRoutingOutbound(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	if err := h.d.Routing.DeleteOutbound(ctx, in.ID); err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.outbound.delete", "routing_outbound", in.ID, nil)
	return nil, nil
}

func (h *handlers) listRoutingGroups(ctx context.Context, _ *struct{}) (*routingGroupsOutput, error) {
	list, err := h.d.Routing.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	return &routingGroupsOutput{Body: list}, nil
}

func (h *handlers) createRoutingGroup(ctx context.Context, in *routingGroupCreateInput) (*routingGroupOutput, error) {
	g, err := h.d.Routing.CreateGroup(ctx, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.group.create", "routing_group", g.ID, groupAudit(g))
	return &routingGroupOutput{Body: g}, nil
}

func (h *handlers) updateRoutingGroup(ctx context.Context, in *routingGroupUpdateInput) (*routingGroupOutput, error) {
	g, err := h.d.Routing.UpdateGroup(ctx, in.ID, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.group.update", "routing_group", g.ID, groupAudit(g))
	return &routingGroupOutput{Body: g}, nil
}

func groupAudit(g domain.EgressGroup) map[string]any {
	return map[string]any{"name": g.Name, "strategy": g.Strategy, "enabled": g.Enabled}
}

func (h *handlers) deleteRoutingGroup(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	if err := h.d.Routing.DeleteGroup(ctx, in.ID); err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.group.delete", "routing_group", in.ID, nil)
	return nil, nil
}

func (h *handlers) listRoutingProfiles(ctx context.Context, _ *struct{}) (*routingProfilesOutput, error) {
	list, err := h.d.Routing.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	return &routingProfilesOutput{Body: list}, nil
}

func (h *handlers) createRoutingProfile(ctx context.Context, in *routingProfileCreateInput) (*routingProfileOutput, error) {
	p, err := h.d.Routing.CreateProfile(ctx, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.profile.create", "routing_profile", p.ID, map[string]any{"name": p.Name})
	return &routingProfileOutput{Body: p}, nil
}

func (h *handlers) updateRoutingProfile(ctx context.Context, in *routingProfileUpdateInput) (*routingProfileOutput, error) {
	p, err := h.d.Routing.UpdateProfile(ctx, in.ID, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.profile.update", "routing_profile", p.ID, map[string]any{"name": p.Name})
	return &routingProfileOutput{Body: p}, nil
}

func (h *handlers) deleteRoutingProfile(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	if err := h.d.Routing.DeleteProfile(ctx, in.ID); err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.profile.delete", "routing_profile", in.ID, nil)
	return nil, nil
}

func (h *handlers) createRoutingRule(ctx context.Context, in *routingRuleCreateInput) (*routingRuleOutput, error) {
	r, err := h.d.Routing.CreateRule(ctx, in.ID, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.rule.create", "routing_rule", r.ID, ruleAudit(r))
	return &routingRuleOutput{Body: r}, nil
}

func (h *handlers) updateRoutingRule(ctx context.Context, in *routingRuleUpdateInput) (*routingRuleOutput, error) {
	r, err := h.d.Routing.UpdateRule(ctx, in.ID, in.RuleID, in.Body)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.rule.update", "routing_rule", r.ID, ruleAudit(r))
	return &routingRuleOutput{Body: r}, nil
}

func ruleAudit(r domain.RoutingRule) map[string]any {
	return map[string]any{"profile_id": r.ProfileID, "name": r.Name, "enabled": r.Enabled, "target_kind": r.TargetKind, "target_id": r.TargetID}
}

func (h *handlers) deleteRoutingRule(ctx context.Context, in *routingRuleIDInput) (*struct{}, error) {
	if err := h.d.Routing.DeleteRule(ctx, in.ID, in.RuleID); err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.rule.delete", "routing_rule", in.RuleID, map[string]any{"profile_id": in.ID})
	return nil, nil
}

// orderRoutingRules puts a profile's rules in the order of ids, which must name every one of
// them once: a stale page can neither drop a rule nor run one twice.
func (h *handlers) orderRoutingRules(ctx context.Context, in *routingRuleOrderInput) (*struct{}, error) {
	ids := in.Body.IDs
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetRoutingProfile(ctx, in.ID); err != nil {
			return err
		}
		have, err := q.ListProfileRoutingRuleIDs(ctx, in.ID)
		if err != nil {
			return err
		}
		if err := setOrder(ids, have, "routing_rule_order_mismatch", func(id, place int64) error {
			return q.SetRoutingRuleSort(ctx, db.SetRoutingRuleSortParams{ID: id, ProfileID: in.ID, Sort: place})
		}); err != nil {
			return err
		}
		return q.TouchRoutingProfile(ctx, db.TouchRoutingProfileParams{ID: in.ID, At: h.d.Now().Unix()})
	})
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "routing.rule.order", "routing_profile", in.ID, map[string]any{"ids": ids})
	return nil, nil
}
