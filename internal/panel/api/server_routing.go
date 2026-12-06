package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/geo"
)

// The server's routing (WF-4): external proxies, groups of ways out, profiles of rules, the
// profiles of each node, the route test and the geo bases. Contract: the operations, paths
// and bodies below are fixed (the web's types are generated from them); the handlers replace
// errRoutingAPITODO.
var errRoutingAPITODO = errors.New("server routing API: not implemented yet")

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
	Code string `json:"code" enum:"node_outdated,node_offline,geo_pending" doc:"node_outdated — версия ноды не знает серверный роутинг; node_offline — нода не отвечает; geo_pending — на ноде ещё нет нужной geo-базы"`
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

func (h *handlers) listRoutingOutbounds(ctx context.Context, _ *struct{}) (*routingOutboundsOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) createRoutingOutbound(ctx context.Context, in *routingOutboundCreateInput) (*routingOutboundOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) updateRoutingOutbound(ctx context.Context, in *routingOutboundUpdateInput) (*routingOutboundOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) deleteRoutingOutbound(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) listRoutingGroups(ctx context.Context, _ *struct{}) (*routingGroupsOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) createRoutingGroup(ctx context.Context, in *routingGroupCreateInput) (*routingGroupOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) updateRoutingGroup(ctx context.Context, in *routingGroupUpdateInput) (*routingGroupOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) deleteRoutingGroup(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) listRoutingProfiles(ctx context.Context, _ *struct{}) (*routingProfilesOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) createRoutingProfile(ctx context.Context, in *routingProfileCreateInput) (*routingProfileOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) updateRoutingProfile(ctx context.Context, in *routingProfileUpdateInput) (*routingProfileOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) deleteRoutingProfile(ctx context.Context, in *routingIDInput) (*struct{}, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) createRoutingRule(ctx context.Context, in *routingRuleCreateInput) (*routingRuleOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) updateRoutingRule(ctx context.Context, in *routingRuleUpdateInput) (*routingRuleOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) deleteRoutingRule(ctx context.Context, in *routingRuleIDInput) (*struct{}, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) orderRoutingRules(ctx context.Context, in *routingRuleOrderInput) (*struct{}, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) getNodeRouting(ctx context.Context, in *routingIDInput) (*nodeRoutingOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) putNodeRouting(ctx context.Context, in *nodeRoutingPutInput) (*nodeRoutingOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) probeNodeRouting(ctx context.Context, in *nodeRoutingProbeInput) (*nodeRoutingProbeOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) testNodeRouting(ctx context.Context, in *nodeRoutingTestInput) (*nodeRoutingTestOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) getRoutingGeo(ctx context.Context, _ *struct{}) (*routingGeoOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) updateRoutingGeo(ctx context.Context, in *routingGeoUpdateInput) (*routingGeoOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) refreshRoutingGeo(ctx context.Context, in *routingGeoRefreshInput) (*routingGeoOutput, error) {
	return nil, errRoutingAPITODO
}

func (h *handlers) listRoutingGeoNames(ctx context.Context, in *routingGeoNamesInput) (*routingGeoNamesOutput, error) {
	return nil, errRoutingAPITODO
}
