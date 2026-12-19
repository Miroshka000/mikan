package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/subsrc"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
)

// The routing of the Clash profiles: what the admin can send where (the catalog), and the
// built-in profile it makes before it is saved (the preview). The own profiles are the
// subscription templates (subtemplates.go).

type routeService struct {
	ID   string `json:"id"`
	Icon string `json:"icon"`
	Name string `json:"name" doc:"По-русски"`
	En   string `json:"name_en"`
}

type routeDirectSet struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	En   string `json:"name_en"`
}

type routesCatalogOutput struct {
	Body struct {
		Services []routeService   `json:"services"`
		Direct   []routeDirectSet `json:"direct"`
	}
}

type routesPreviewInput struct {
	Body struct {
		SubRouting string         `json:"sub_routing" enum:"ru_direct,all,blocked"`
		SubRoutes  routing.Routes `json:"sub_routes"`
		SubRules   *string        `json:"sub_rules,omitempty" maxLength:"65536" doc:"Свои правила вместо сохранённых"`
		GroupMain  *string        `json:"sub_group_main,omitempty" maxLength:"200" doc:"Имя главной группы вместо сохранённого"`
		GroupAuto  *string        `json:"sub_group_auto,omitempty" maxLength:"200" doc:"Имя группы автовыбора вместо сохранённого"`
	}
}

type routesPreviewOutput struct {
	Body struct {
		Profile string `json:"profile" doc:"Профиль Clash (YAML) пользователя со всеми подключениями; ключи — заглушки"`
		// Notes are empty for a starter.
		Notes []submodel.Note   `json:"notes" doc:"Что ядра sing-box и Xray делают с профилем, которого не могут передать как есть: ближайший вид группы; сервер, правило, список, политика DNS или категория, которые они опускают. И цели правил и сервисов, у которых нет серверов (target_empty): они идут в главную группу"`
		Geo   *subsrc.GeoWeight `json:"geo,omitempty" doc:"Размер geoip и geosite профиля и превышение лимита iOS (50 МиБ)"`
	}
}

func (h *handlers) registerRoutes() {
	huma.Register(h.api, huma.Operation{OperationID: "routes-catalog", Method: http.MethodGet, Path: "/api/v1/settings/routes/catalog", Summary: "Сервисы и списки для маршрутизации", Tags: []string{"settings"}}, h.routesCatalog)
	huma.Register(h.api, huma.Operation{OperationID: "routes-preview", Method: http.MethodPost, Path: "/api/v1/settings/routes/preview", Summary: "Профиль Clash с этой маршрутизацией, без сохранения", Tags: []string{"settings"}}, h.routesPreview)
}

func (h *handlers) routesCatalog(context.Context, *struct{}) (*routesCatalogOutput, error) {
	out := &routesCatalogOutput{}
	out.Body.Services = []routeService{}
	for _, s := range routing.Services {
		out.Body.Services = append(out.Body.Services, routeService{ID: s.ID, Icon: s.Icon, Name: s.Name, En: s.NameEN})
	}
	out.Body.Direct = []routeDirectSet{}
	for _, d := range routing.DirectSets {
		out.Body.Direct = append(out.Body.Direct, routeDirectSet{ID: d.ID, Name: d.Name, En: d.NameEN})
	}
	return out, nil
}

// targetsHave is what a save checks a target of a node or an inbound by (routing.Routes.Check,
// routing.CheckRules): one the panel has, the nodes and the inbounds read once, or one a saved
// routing names already (savedTargets). Deleted since, that one goes to the main group in the
// profiles, and a save of something else is not refused for it.
func (h *handlers) targetsHave(ctx context.Context) (func(routing.Target) bool, error) {
	have, err := h.savedTargets(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	inbounds, err := h.d.Store.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		have[routing.Target{Kind: routing.ToNode, Node: n.ID}] = true
	}
	for _, in := range inbounds {
		have[routing.Target{Kind: routing.ToInbound, Inbound: in.ID}] = true
	}
	return func(t routing.Target) bool { return have[t] }, nil
}

// savedTargets are the targets of servers the saved routing names: the settings' (sub_routes,
// sub_rules) and each simple template's.
func (h *handlers) savedTargets(ctx context.Context) (map[routing.Target]bool, error) {
	routes, _, err := settings.Get[routing.Routes](ctx, h.d.Settings, settings.KeyRoutes)
	if err != nil {
		return nil, err
	}
	rules, err := h.d.Settings.String(ctx, settings.KeyRules)
	if err != nil {
		return nil, err
	}
	out := routing.ServersNamed(routes, rules)
	templates, err := h.d.Store.Q.ListSimpleSubTemplates(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range templates {
		r := subsrc.TemplateRoutingOf(t.Routing.String)
		maps.Copy(out, routing.ServersNamed(r.Routes, r.Rules))
	}
	return out, nil
}

func (h *handlers) routesPreview(ctx context.Context, in *routesPreviewInput) (*routesPreviewOutput, error) {
	if h.d.RoutesPreview == nil {
		return nil, huma.Error503ServiceUnavailable("preview_unavailable")
	}
	// A node or an inbound that is gone is no refusal here: its routes go to the main group,
	// and the preview's notes tell of it.
	if err := in.Body.SubRoutes.Check(nil); err != nil {
		return nil, fieldErr("body.sub_routes", err.Error())
	}
	req := subsrc.PreviewRequest{Mode: routing.ParseMode(in.Body.SubRouting), Routes: in.Body.SubRoutes, Rules: in.Body.SubRules}
	if in.Body.GroupMain != nil || in.Body.GroupAuto != nil {
		// The saved names with the given ones over them, checked as a save would check them.
		g, err := subsrc.LoadGroups(ctx, h.d.Settings)
		if err != nil {
			return nil, err
		}
		if in.Body.GroupMain != nil {
			g.Main = strings.TrimSpace(*in.Body.GroupMain)
		}
		if in.Body.GroupAuto != nil {
			g.Auto = strings.TrimSpace(*in.Body.GroupAuto)
		}
		if bad := h.checkGroups(ctx, g); len(bad) > 0 {
			return nil, fieldErrs(bad...)
		}
		req.Groups = &g
	}
	pv, err := h.d.RoutesPreview(ctx, req)
	if errors.Is(err, submodel.ErrNoProxies) {
		return nil, huma.Error409Conflict("no_proxies")
	}
	if err != nil {
		return nil, err
	}
	out := &routesPreviewOutput{}
	out.Body.Profile, out.Body.Notes, out.Body.Geo = string(pv.Profile), pv.Notes, pv.Geo
	if out.Body.Notes == nil {
		out.Body.Notes = []submodel.Note{}
	}
	return out, nil
}
