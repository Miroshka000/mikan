package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

type CascadeHop struct {
	NodeID int64  `json:"node_id"`
	Name   string `json:"name"`
}

type ProbeView struct {
	OK        bool      `json:"ok"`
	IP        string    `json:"ip,omitempty" doc:"Адрес, который видят сайты"`
	Colo      string    `json:"colo,omitempty"`
	Error     string    `json:"error,omitempty" doc:"Почему проверка не прошла: timeout, https_timeout, dns, tls, refused, not_loaded, bad_answer, failed. Проверка внешнего прокси называет вместо них вероятную причину по его полям, где может: proxy_private (адрес прокси — свой сервер ноды или частная сеть), proxy_dns (имя сервера прокси не находится), proxy_auth (логин или пароль socks5, http), proxy_closed (сервер закрыл соединение на запросе: UUID, flow, пароль, шифр, транспорт или нет выхода к сайту проверки), no_tls (TLS или REALITY к серверу без TLS), tls_name (сертификат сервера на другое имя, чем SNI), tls_cert (сертификату сервера не верит ни один корень или он просрочен), reality_auth (сервер REALITY не узнал клиента: публичный ключ, short id, SNI), reality_sni (сервер REALITY отдал сертификат своего сайта: SNI), transport (сервер не принял запрос WebSocket или XHTTP: путь, Host, транспорт), not_vless (сервер ответил не по VLESS: транспорт, REALITY). Ноды до 0.5.4.0-rc.3 их не называют"`
	CheckedAt time.Time `json:"checked_at"`
	LatencyMs int64     `json:"latency_ms,omitempty" doc:"Сколько шёл HTTPS-запрос проверки через выход, мс"`
}

// probeView is what the pages see of a node's check through one of its outbounds.
func probeView(p nodeapi.ProbeResult) *ProbeView {
	return &ProbeView{OK: p.OK, IP: p.IP, Colo: p.Colo, Error: p.Error, CheckedAt: p.CheckedAt, LatencyMs: p.LatencyMs}
}

type CascadeExit struct {
	CascadeHop
	Inbounds []string   `json:"inbounds" doc:"Подключения этой ноды, которые выходят через ту ноду"`
	Relay    bool       `json:"relay" doc:"Через неё идёт и трафик, который другие ноды передают через эту"`
	Probe    *ProbeView `json:"probe,omitempty" doc:"Проверка с этой ноды: какой IP видят сайты через цепочку"`
	// TransportIPVersion is how this node reaches that one's relay (domain.ExitTransport);
	// IPv6Ready says whether IPv6 is there for the link, AutoIPv6 whether auto tries it first.
	TransportIPVersion string `json:"transport_ip_version" enum:"auto,ipv4,ipv6,ipv4-prefer,ipv6-prefer" doc:"Как эта нода ходит к служебному входу той: auto — решает панель (сначала по IPv6, если обе ноды выходят в интернет по IPv6 и ту ноду знают по имени, иначе как раньше), ipv4 или ipv6 — только так, ipv4-prefer или ipv6-prefer — сначала так: откат на другой протокол бывает только к ноде, которую знают по имени, а для ipv6-prefer ещё и без заданного ей ipv6_host"`
	IPv6Ready          bool   `json:"ipv6_ready" doc:"Обе ноды выходят в интернет по IPv6 и у той есть IPv6-адрес: связь может идти по IPv6"`
	AutoIPv6           bool   `json:"auto_ipv6" doc:"auto сейчас идёт сначала по IPv6 и откатывается на IPv4: ipv6_ready и ту ноду знают по имени. Ноду по IP-адресу auto оставляет на нём: по IPv6 её включают выбором ipv6 или ipv6-prefer"`
}

// CascadeLinkInput is how this node reaches the relay of one of its exits.
type CascadeLinkInput struct {
	NodeID             int64  `json:"node_id" minimum:"1" doc:"Нода выхода, одна из exits"`
	TransportIPVersion string `json:"transport_ip_version" enum:"auto,ipv4,ipv6,ipv4-prefer,ipv6-prefer" doc:"auto — решает панель, ipv4 или ipv6 — только так, ipv4-prefer или ipv6-prefer — сначала так, с откатом на другой протокол только к ноде, которую знают по имени (для ipv6-prefer ещё и без её ipv6_host). ipv6 нужен IPv6-адрес у ноды выхода"`
}

// The states of a relay's listener on the node (CascadeRelay.Listener).
const (
	relayUp      = "ok"
	relayBusy    = "busy"    // another program holds the port
	relayFailed  = "failed"  // it could not start, for another reason
	relayUnknown = "unknown" // the node does not answer, or has not applied the relay yet
)

type CascadeRelay struct {
	Port          string       `json:"port"`
	Sources       []CascadeHop `json:"sources" doc:"Ноды, которые выходят через эту"`
	Outbound      string       `json:"outbound" enum:"direct,warp,node" doc:"Куда эта нода выпускает их трафик, который не взяли её правила (rules)"`
	ExitNodeID    *int64       `json:"exit_node_id,omitempty"`
	Rules         bool         `json:"rules" doc:"Трафик других нод сначала идёт по правилам роутинга этой ноды: по тем, что не называют ни подключений, ни клиентов и решают по адресу, порту или сети; что они не взяли, идёт по outbound"`
	RulesOutdated bool         `json:"rules_outdated,omitempty" doc:"Нода старше этой настройки (0.5.3.2-rc.2): её правила трафик других нод не берут, он весь идёт по outbound, пока ноду не обновят"`
	Listener      string       `json:"listener" enum:"ok,busy,failed,unknown" doc:"Слушает ли нода порт служебного входа: busy, если порт занят другой программой"`
	Error         string       `json:"error,omitempty" doc:"Почему служебный вход не запустился, как сказала нода"`
	Dest          string       `json:"dest" doc:"Сайт маскировки REALITY служебного входа, host:port"`
	ServerName    string       `json:"server_name" doc:"Имя сайта (SNI), под которое маскируются подключения нод к служебному входу"`
	AutoSNI       bool         `json:"auto_sni" doc:"Сайт держит панель: как у протоколов ноды, иначе подобранный рядом с сервером, и меняет его, когда он перестал работать"`
	Target        string       `json:"target" enum:"own,protocol,picked,default,manual" doc:"Откуда сайт: own - свой домен сервера, protocol - как у протоколов ноды, picked - подобран рядом с сервером, default - www.microsoft.com, пока лучшего нет, manual - задан админом"`
	AutoPort      bool         `json:"auto_port" doc:"Порт держит панель: переносит его, если порт занят другой программой или его режут между серверами (при включённом «Менять порт, если его блокируют»); false - порт задан админом и не меняется сам"`
}

type CascadeView struct {
	Relay *CascadeRelay `json:"relay,omitempty" doc:"Служебный вход для других нод; есть, когда кто-то выходит через эту ноду"`
	Exits []CascadeExit `json:"exits" doc:"Ноды, через которые эта нода выпускает трафик"`
}

type cascadeOutput struct{ Body CascadeView }

type cascadePatchInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Outbound   string `json:"outbound,omitempty" enum:"direct,warp,node" doc:"Куда выпускать трафик других нод, пришедший через эту, который не взяли её правила; нет — как было"`
		ExitNodeID int64  `json:"exit_node_id,omitempty" minimum:"0"`
		Rules      *bool  `json:"rules,omitempty" doc:"true: трафик других нод сначала идёт по правилам роутинга этой ноды, остальное — по outbound; false: весь по outbound; нет — как было. Включение, при котором трафик пошёл бы по кругу или через слишком много нод, отклоняется"`
		AutoSNI    *bool  `json:"auto_sni,omitempty" doc:"true: сайт маскировки служебного входа держит панель; false: dest и server_name задают его"`
		Dest       string `json:"dest,omitempty" maxLength:"255" doc:"Сайт маскировки служебного входа, host:port; с auto_sni: false"`
		ServerName string `json:"server_name,omitempty" maxLength:"253" doc:"Имя для подключений нод; нужно, когда в dest IP"`
		AutoPort   *bool  `json:"auto_port,omitempty" doc:"true: порт служебного входа держит панель; false: port задаёт его"`
		Port       string `json:"port,omitempty" maxLength:"5" doc:"Порт служебного входа, один TCP-порт; с auto_port: false"`
		// Exits are how this node reaches the relays of its exits, one link each.
		Exits []CascadeLinkInput `json:"exits,omitempty" maxItems:"64" doc:"Как эта нода ходит к служебным входам своих нод выхода: только названные, остальные как были"`
	}
}

func (h *handlers) registerCascade() {
	tags := []string{"node"}
	huma.Register(h.api, huma.Operation{OperationID: "get-node-cascade", Method: http.MethodGet, Path: "/api/v1/nodes/{id}/cascade", Summary: "Каскад ноды: выходы и служебный вход", Tags: tags}, h.getCascade)
	huma.Register(h.api, huma.Operation{OperationID: "update-node-cascade", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPatch, Path: "/api/v1/nodes/{id}/cascade", Summary: "Куда нода выпускает трафик других нод", Tags: tags}, h.patchCascade)
}

// cascadeRefusals are the domain's refusals of an exit the API reports by their own code.
var cascadeRefusals = []error{domain.ErrExitSelf, domain.ErrExitCycle, domain.ErrExitLong, domain.ErrExitOff, domain.ErrNoPort}

// cascadeError maps the domain's refusals to the API's codes.
func cascadeError(err error, field string) error {
	for _, e := range cascadeRefusals {
		if errors.Is(err, e) {
			return huma.Error422UnprocessableEntity("cascade", &huma.ErrorDetail{Location: "body." + field, Message: e.Error()})
		}
	}
	if errors.Is(err, domain.ErrNotFound) {
		return huma.Error422UnprocessableEntity("cascade", &huma.ErrorDetail{Location: "body." + field, Message: "exit_not_found"})
	}
	return err
}

// relayListener is the state of the relay's listener in a health check, and the node's
// words when it failed. A node that runs another port than the row's has not caught up
// with a move yet: what it says is not about this port.
func relayListener(hv nodesync.HealthView, port string) (state, why string) {
	if !hv.OK || hv.Ports[nodeapi.RelayListener] != port {
		return relayUnknown, ""
	}
	for _, l := range hv.Listeners {
		switch {
		case l.Name != nodeapi.RelayListener:
		case l.OK:
			return relayUp, ""
		case l.Busy():
			return relayBusy, l.Error
		default:
			return relayFailed, l.Error
		}
	}
	return relayUnknown, ""
}

// hostOf is what a node last said listens on its server; nil when nobody knows.
func (h *handlers) hostOf(id int64) *nodeapi.HostPorts {
	if h.d.Nodes == nil {
		return nil
	}
	if hv, ok := h.d.Nodes.Health(id); ok {
		return hv.HostPorts()
	}
	return nil
}

func (h *handlers) getCascade(ctx context.Context, in *nodeIDInput) (*cascadeOutput, error) {
	node, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	q := h.d.Store.Q
	nodes, err := q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	ins, err := q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	relay, err := h.relayView(ctx, node, nodes, ins, names)
	if err != nil {
		return nil, err
	}
	out := &cascadeOutput{Body: CascadeView{Relay: relay, Exits: []CascadeExit{}}}
	idx := map[int64]int{}
	exit := func(id int64) *CascadeExit {
		if i, ok := idx[id]; ok {
			return &out.Body.Exits[i]
		}
		idx[id] = len(out.Body.Exits)
		out.Body.Exits = append(out.Body.Exits, CascadeExit{CascadeHop: CascadeHop{NodeID: id, Name: names[id]}, Inbounds: []string{}})
		return &out.Body.Exits[len(out.Body.Exits)-1]
	}
	for _, i := range ins {
		if i.NodeID == in.ID && i.ExitNodeID.Valid {
			e := exit(i.ExitNodeID.Int64)
			e.Inbounds = append(e.Inbounds, i.Name)
		}
	}
	// The relay goes on to its exit only while some node leaves through it now.
	if relay != nil && len(relay.Sources) > 0 && relay.ExitNodeID != nil {
		exit(*relay.ExitNodeID).Relay = true
	}
	if err := h.exitTransports(ctx, in.ID, nodes, out.Body.Exits); err != nil {
		return nil, err
	}
	h.probeExits(ctx, in.ID, out.Body.Exits)
	return out, nil
}

// relayView is node n's relay as the cascade page shows it, nil when it has none; nodes and
// ins are all the panel's, names the nodes' names by id. The relay runs only while some node
// leaves through it now: its sources.
func (h *handlers) relayView(ctx context.Context, n db.Node, nodes []db.Node, ins []db.Inbound, names map[int64]string) (*CascadeRelay, error) {
	r, err := h.d.Store.Q.GetNodeRelay(ctx, n.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	users, err := h.relaySources(ctx, n.ID, nodes, ins)
	if err != nil {
		return nil, err
	}
	var own []db.Inbound
	for _, i := range ins {
		if i.NodeID == n.ID {
			own = append(own, i)
		}
	}
	dest, sni := domain.RelayTargetOf(r)
	v := &CascadeRelay{Port: r.Port, Sources: []CascadeHop{}, Outbound: r.Outbound, Rules: r.Rules != 0, RulesOutdated: h.transitOutdated(n),
		Listener: relayUnknown, Dest: dest, ServerName: sni, AutoSNI: r.AutoSni != 0, Target: domain.RelayTargetSource(r, own), AutoPort: r.AutoPort != 0}
	for _, u := range users {
		v.Sources = append(v.Sources, CascadeHop{NodeID: u.SrcNodeID, Name: names[u.SrcNodeID]})
	}
	if r.ExitNodeID.Valid {
		id := r.ExitNodeID.Int64
		v.Outbound, v.ExitNodeID = "node", &id
	}
	if len(users) > 0 && h.d.Nodes != nil {
		if hv, ok := h.d.Nodes.Health(n.ID); ok {
			v.Listener, v.Error = relayListener(hv, r.Port)
		}
	}
	return v, nil
}

// relaySources are the keys at node id's relay whose nodes leave through it now; nodes and ins
// are all the panel's.
func (h *handlers) relaySources(ctx context.Context, id int64, nodes []db.Node, ins []db.Inbound) ([]db.RelayUser, error) {
	q := h.d.Store.Q
	users, err := q.ListRelayUsers(ctx, id)
	if err != nil {
		return nil, err
	}
	relays, err := q.ListNodeRelays(ctx)
	if err != nil {
		return nil, err
	}
	// The routing's rules and groups send other nodes' traffic through this one as well.
	routing, err := domain.RoutingExits(ctx, q)
	if err != nil {
		return nil, err
	}
	return domain.NewCascade(nodes, ins, relays).WithRouting(routing).RelaySources(id, users), nil
}

// transitOutdated says whether node n is known to run a release whose rules do not take the
// traffic other nodes pass through it (nodeapi.TransitRulesSince): the panel's own node runs
// the panel's build, another goes by the version it reported.
func (h *handlers) transitOutdated(n db.Node) bool {
	if n.Address == "" || h.d.Nodes == nil {
		return false
	}
	hv, ok := h.d.Nodes.Health(n.ID)
	return ok && nodeapi.VersionLacks(hv.Health.Version, nodeapi.TransitRulesSince)
}

// probeExits fills in the checks node id made through its exits: the IP the sites see.
func (h *handlers) probeExits(ctx context.Context, id int64, exits []CascadeExit) {
	if h.d.Nodes == nil {
		return
	}
	for i := range exits {
		e := &exits[i]
		if p, err := h.d.Nodes.Probe(ctx, id, nodeapi.ExitName(e.NodeID)); err == nil {
			e.Probe = probeView(p)
		}
	}
}

func (h *handlers) patchCascade(ctx context.Context, in *cascadePatchInput) (*cascadeOutput, error) {
	node, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	b := in.Body
	// The admin's own site is checked as an inbound's, before anything is written: a name
	// that leads to a private network is refused.
	manual := b.AutoSNI != nil && !*b.AutoSNI
	if manual {
		if strings.TrimSpace(b.Dest) == "" {
			return nil, fieldErr("body.dest", "dest_format")
		}
		if err := h.d.Inbounds.CheckRelayTarget(ctx, node, b.Dest, b.ServerName); err != nil {
			return nil, relayTargetError(err)
		}
	}
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if b.Outbound != "" || b.Rules != nil || b.AutoSNI != nil || b.AutoPort != nil {
			if err := h.patchRelay(ctx, q, in, manual); err != nil {
				return err
			}
		}
		return h.setLinks(ctx, q, in.ID, b.Exits)
	})
	if err != nil {
		return nil, cascadePatchError(err)
	}
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node.cascade", "node", strconv.FormatInt(in.ID, 10), cascadeDetails(in, manual))
	return h.getCascade(ctx, &nodeIDInput{ID: in.ID})
}

// cascadeDetails is what the journal keeps of a cascade patch; manual says the admin set the
// relay's site.
func cascadeDetails(in *cascadePatchInput, manual bool) map[string]any {
	b := in.Body
	details := map[string]any{"outbound": b.Outbound, "exit_node_id": b.ExitNodeID}
	if len(b.Exits) > 0 {
		details["exits"] = b.Exits
	}
	if b.Rules != nil {
		details["rules"] = *b.Rules
	}
	if b.AutoSNI != nil {
		details["auto_sni"] = *b.AutoSNI
		if manual {
			details["dest"], details["server_name"] = strings.TrimSpace(b.Dest), strings.TrimSpace(b.ServerName)
		}
	}
	if b.AutoPort != nil {
		details["auto_port"] = *b.AutoPort
		if !*b.AutoPort {
			details["port"] = strings.TrimSpace(b.Port)
		}
	}
	return details
}

// patchRelay is a patch's part of the node's relay, on the caller's transaction: where the
// relay sends what other nodes pass on (domain.SetRelayRoute), whether the node's rules take
// it first (domain.SetRelayRules, judged with the route the patch sets), its site and its
// port. The relay is made even before anyone uses the node as an exit: the route is ready
// when they do.
func (h *handlers) patchRelay(ctx context.Context, q *db.Queries, in *cascadePatchInput, manual bool) error {
	b := in.Body
	n, err := q.GetNode(ctx, in.ID)
	if err != nil {
		return err
	}
	if _, err := domain.EnsureRelay(ctx, q, n, h.d.Now(), h.hostOf(n.ID)); err != nil {
		return err
	}
	if b.Outbound != "" {
		if err := domain.SetRelayRoute(ctx, q, in.ID, b.Outbound, b.ExitNodeID, h.d.Now(), h.hostOf); err != nil {
			return err
		}
	}
	if b.Rules != nil {
		if err := domain.SetRelayRules(ctx, q, in.ID, *b.Rules); err != nil {
			return err
		}
	}
	switch {
	case manual:
		_, err = domain.SetRelayTarget(ctx, q, in.ID, strings.TrimSpace(b.Dest), strings.TrimSpace(b.ServerName), false)
	case b.AutoSNI != nil:
		// Back to the panel: the site of the node's protocols at once; else the tuner finds
		// one next to the server.
		_, err = domain.SetRelayAuto(ctx, q, in.ID)
	}
	if err != nil || b.AutoPort == nil {
		return err
	}
	port := ""
	if !*b.AutoPort {
		if port = strings.TrimSpace(b.Port); port == "" {
			return domain.ErrBadPort
		}
	}
	return domain.SetRelayPort(ctx, q, n, port, *b.AutoPort)
}

// cascadePatchError maps what a cascade patch was refused for to the API's codes: a switch of
// the rules into a loop is the routing's refusal at body.rules.
func cascadePatchError(err error) error {
	var pe *proto.Error
	var busy *domain.PortInUseError
	var link *linkError
	var rules *domain.RoutingError
	switch {
	case errors.As(err, &link):
		return link.field()
	case errors.As(err, &rules):
		return routingError(err)
	case errors.As(err, &pe):
		return relayTargetError(err)
	case errors.Is(err, domain.ErrBadPort):
		return fieldErr("body.port", "bad_port")
	case errors.As(err, &busy):
		return portError(err)
	}
	return cascadeError(err, "exit_node_id")
}

// relayTargetError names the field of a relay site the admin set: the name, when a site
// given by IP has none, else the site.
func relayTargetError(err error) error {
	var pe *proto.Error
	if !errors.As(err, &pe) {
		return err
	}
	location := "body.dest"
	if pe.Code == "reality_sni" {
		location = "body.server_name"
	}
	return fieldErr(location, pe.Code)
}
