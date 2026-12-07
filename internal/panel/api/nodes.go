package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/tgate"
	"mikan/internal/release"
)

type NodeInfo struct {
	ID         int64  `json:"id"`
	Name       string `json:"name" doc:"Группа в подписке, например «🇳🇱 Нидерланды»; её флаг — префикс имён подключений"`
	Local      bool   `json:"local" doc:"Своя нода панели"`
	Address    string `json:"address" doc:"host:port API ноды; пусто у своей ноды"`
	Host       string `json:"host" doc:"Адрес для клиентов: домен ноды, без него server_host"`
	ServerHost string `json:"server_host" doc:"IP или имя сервера, как его задали: по нему панель ходит в API ноды; пусто у своей ноды"`
	Domain     string `json:"domain"`
	PublicName string `json:"public_name" doc:"Публичное имя для канала состояния; пустое — нода скрыта из списка"`
	Enabled    bool   `json:"enabled"`
	Inbounds   int    `json:"inbounds"`
	Status     string `json:"status" enum:"ok,error,unknown"`
	Error      string `json:"error,omitempty" doc:"Слова ошибки связи как есть, для «подробнее»"`
	// Why the panel cannot reach the node, since when, and when it last could; the node's
	// clock against the panel's; its last hello.
	ErrorCode   string            `json:"error_code,omitempty" enum:"timeout,refused,unreachable,dns,pin_mismatch,tls,http_status,unknown" doc:"Почему панель не достучалась до ноды"`
	ErrorParams map[string]string `json:"error_params,omitempty" doc:"host и port адреса API ноды, status ответа"`
	ErrorSince  *time.Time        `json:"error_since,omitempty" doc:"С какого момента нет связи"`
	LastOKAt    *time.Time        `json:"last_ok_at,omitempty" doc:"Когда нода последний раз отвечала (с запуска панели)"`
	ClockSkew   *int64            `json:"clock_skew,omitempty" doc:"Часы ноды минус часы панели, секунды; нет у старых нод"`
	Hello       *NodeHello        `json:"hello,omitempty" doc:"Последний hello ноды после запуска: достучалась ли панель в ответ"`
	Version     string            `json:"version,omitempty"`
	Listeners   int               `json:"listeners"`
	ListenersOK int               `json:"listeners_ok"`
	Conns       int               `json:"conns"`
	CPUPercent  float64           `json:"cpu_percent" doc:"Загрузка процессора всего сервера, не только ноды"`
	ProcCPU     *float64          `json:"proc_cpu_percent,omitempty" doc:"Доля процессора самого процесса ноды (вся машина = 100); нет у нод до 0.5.0.4"`
	MemUsed     uint64            `json:"mem_used"`
	MemTotal    uint64            `json:"mem_total"`
	CheckedAt   *time.Time        `json:"checked_at,omitempty"`
	// Traffic24h is what the node carried in the last day, both ways.
	Traffic24h int64 `json:"traffic_24h" doc:"Сколько унесла нода за последние сутки (вверх и вниз вместе), байты; у только что добавленной ноды 0"`
	// Cascade is the other nodes' cascades through this one: the relay's open connections
	// by source node, and what it carried for them in the last day.
	Cascade    []CascadeConns `json:"cascade" doc:"Открытые сейчас подключения каскада других нод через эту, по ноде-источнику; пусто без каскада и у нод до 0.5.1.1-rc.14"`
	Cascade24h int64          `json:"cascade_24h" doc:"Сколько нода унесла за сутки для каскада других нод (вверх и вниз вместе), байты; в traffic_24h не входит: этих пользователей считает нода-источник"`
	// Behind: the node runs an older version than the panel.
	Behind bool `json:"behind" doc:"Нода старее панели"`
	// CanUpdate: the panel can update the node itself (a remote node that answers and has
	// the update endpoint, version 0.5.0.2 or later). An older node is updated once by hand.
	CanUpdate bool `json:"can_update" doc:"Панель может обновить ноду сама: удалённая, отвечает, версия 0.5.0.2 или новее; старую обновляют один раз вручную командой mikan update на её сервере"`
	// Update is how the last update of the node goes or went.
	Update *nodeapi.UpdateStatus `json:"update,omitempty" doc:"Как идёт или прошло обновление ноды"`
	// Certificate is the node's own one for its protocols on the node's TLS; nil: the
	// node uses its self-signed certificate.
	Certificate *NodeCertView `json:"certificate,omitempty"`
	// TLS is the certificate its protocols on TLS use now; nil when not known.
	TLS *NodeTLSView `json:"tls,omitempty"`
	// FairShare splits ChannelMbps evenly between the users moving traffic through the node.
	FairShare bool `json:"fair_share" doc:"Канал ноды делится поровну между теми, кто сейчас качает"`
	// BalanceGroup and Capacity: the node shares its group's clients out (domain.Balancer).
	BalanceGroup string `json:"balance_group" doc:"Группа балансировки; пусто — вне групп"`
	// HTTPRedirect: plain HTTP on port 80 gets 301 to https; RedirectError says why the
	// node could not (another program holds the port).
	HTTPRedirect  bool   `json:"http_redirect" doc:"HTTP на порту 80 получает 301 на https"`
	RedirectError string `json:"redirect_error,omitempty" doc:"Почему нода не смогла занять порт 80"`
	// SNIRouter: the node shares its TCP 443 between the inbounds marked for it;
	// RouterError says why it could not take the port.
	SNIRouter   bool   `json:"sni_router" doc:"Порт 443 ноды делят подключения по имени TLS (SNI-роутер)"`
	RouterError string `json:"router_error,omitempty" doc:"Почему нода не смогла занять порт 443"`
	// SNIByKey: REALITY inbounds behind the router may share a name, told apart by key.
	SNIByKey bool `json:"sni_by_key" doc:"Протоколы REALITY за общим 443 могут маскироваться под одно имя: нода узнаёт клиента каждого по его ключу"`
	// SelfSteal: the node's REALITY protocols may show its own domain as their site, on a site
	// of the node's own (the panel itself on the panel's node); SelfStealError says why the
	// node could not take the port of that site on loopback.
	SelfSteal      bool   `json:"self_steal" doc:"Протоколы REALITY ноды могут маскироваться под её собственный домен: нода сама отдаёт сайт с сертификатом домена (у ноды панели это панель). У удалённой ноды появляется, когда у неё есть домен с публичным сертификатом и версия 0.5.2.1-rc.16 или новее"`
	SelfStealError string `json:"self_steal_error,omitempty" doc:"Почему нода не смогла запустить свой сайт на loopback: порт занят другой программой"`
	// The node's IPv6 for the cascades of other nodes: the admin's address, the one the node
	// found and whether the internet answered it over IPv6; how its traffic leaves for the
	// internet; the country of its server.
	IPv6Host        string `json:"ipv6_host" doc:"IPv6-адрес ноды, заданный админом: на него идут каскады других нод по IPv6; пусто — найденный нодой"`
	IPv6Detected    string `json:"ipv6_detected" doc:"Публичный IPv6-адрес, который нода нашла у себя; пусто — нет или нода старше 0.5.2.1-rc.16"`
	IPv6OK          bool   `json:"ipv6_ok" doc:"Нода выходит в интернет по IPv6: соединение по IPv6 прошло при последней проверке"`
	EgressIPVersion string `json:"egress_ip_version" enum:",ipv4,ipv6,ipv4-prefer,ipv6-prefer" doc:"Как трафик клиентов уходит с ноды в интернет: ipv4 или ipv6 — только так, ipv4-prefer и ipv6-prefer — сначала так; пусто — как решит система"`
	Country         string `json:"country" doc:"Страна сервера ноды, код ISO из двух букв (NL, DE); пусто — не задана"`
	// FrontPage is the built-in page strangers get on the node's own domain through the
	// shared 443.
	FrontPage string `json:"front_page" enum:",maintenance,cats,custom" doc:"Заглушка для посторонних: её отдают протоколы VLESS и Trojan с XHTTP, WebSocket или gRPC на чужие запросы вместо пустого 404, а с общим портом 443 и домен ноды; пусто — нет, maintenance — технические работы, cats — котики-кликер"`
	// InAuto: the node's servers are in the subscriptions' automatic choice.
	InAuto bool `json:"in_auto" doc:"Серверы ноды входят в «Авто» подписки; выключено — только в списке и группе страны, например сервер для белых списков"`
	// Billing is the node's server at its provider; NextPayment and VPSTraffic are what the
	// panel makes of it today.
	Billing     NodeBilling `json:"billing"`
	NextPayment string      `json:"next_payment,omitempty" doc:"Ближайшая оплата сегодня или позже, YYYY-MM-DD (UTC); нет — оплата не задана или разовая прошла"`
	VPSTraffic  *VPSTraffic `json:"vps_traffic,omitempty" doc:"Трафик тарифа сервера за текущий период; только с billing.traffic_limit"`
	// APILockdown: the node's API answers only the panel's addresses and APIAllow;
	// APILockError says why the node's server has no firewall rule for it (the node refuses
	// strangers in its own listener all the same).
	APILockdown  bool     `json:"api_lockdown" doc:"API ноды отвечает только адресам панели"`
	APIAllow     []string `json:"api_allow" doc:"Сети и адреса, которые админ добавил к адресам панели"`
	APILockError string   `json:"api_lock_error,omitempty" doc:"Почему на сервере ноды нет правила файрвола для API"`
	// OwnPorts: what the admin leaves open to the node's users on its server's own addresses.
	OwnPorts    []int  `json:"own_ports" doc:"Порты адреса самого сервера, которые админ открыл клиентам этой ноды, кроме 80, 443 и, на ноде панели, портов панели и подписок: они открыты всегда"`
	Capacity    *int64 `json:"capacity" doc:"Мест для клиентов в группе; null — без ограничения"`
	ChannelMbps *int64 `json:"channel_mbps" doc:"Ширина канала ноды, Мбит/с в каждую сторону; null — не задана"`

	// Tags are the admin's labels of the node, as a user's.
	Tags []string `json:"tags" doc:"Метки ноды: свои слова админа, по ним фильтруют список"`
	// Mode is the node's configuration mode (auto, manual, expert).
	Mode            string   `json:"mode" enum:"auto,manual,expert" doc:"Режим настройки ноды: auto — с дефолтными подключениями, manual — вручную по схеме, expert — расширенный"`
	MissingDefaults []string `json:"missing_defaults,omitempty" doc:"Пресеты по умолчанию, которых сейчас нет на этой ноде"`
	// CustomFields are the values of the admin's own fields of nodes (customfields.go).
	CustomFields map[string]string `json:"custom_fields" doc:"Свои поля админа (GET /api/v1/custom-fields, scope node) по ключу; поля без значения нет в объекте"`
}

type nodesOutput struct{ Body []NodeInfo }
type nodeInfoOutput struct{ Body NodeInfo }

type nodeKeyOutput struct {
	Body struct {
		Node    NodeInfo `json:"node"`
		Key     string   `json:"key" doc:"Ключ подключения ноды: показывается один раз"`
		Command string   `json:"command" doc:"Команда установки на сервере ноды"`
	}
}

type createNodeInput struct {
	Body struct {
		Name    string   `json:"name" maxLength:"200"`
		Host    string   `json:"host" maxLength:"253" doc:"IP или имя сервера ноды"`
		Domain  string   `json:"domain,omitempty" maxLength:"253" doc:"Домен для Hysteria2/TUIC и ссылок (необязательно)"`
		APIPort int      `json:"api_port,omitempty" minimum:"1" maximum:"65535" doc:"Порт API ноды; по умолчанию случайный"`
		Mode    string   `json:"mode,omitempty" enum:"auto,manual,expert" doc:"Режим ноды: по умолчанию — из настроек панели"`
		Tags    []string `json:"tags,omitempty" maxItems:"20" doc:"Метки ноды, как у пользователя"`
	}
}

type patchNodeInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name       *string `json:"name,omitempty" maxLength:"200"`
		PublicName *string `json:"public_name,omitempty" maxLength:"80" doc:"Публичное имя ноды; пустое — не публиковать её в канале"`
		Host       *string `json:"host,omitempty" maxLength:"253"`
		Domain     *string `json:"domain,omitempty" maxLength:"253"`
		Enabled    *bool   `json:"enabled,omitempty"`
		FairShare  *bool   `json:"fair_share,omitempty" doc:"Делить канал ноды поровну между теми, кто сейчас качает; нужен channel_mbps"`
		// The node's channel each way, which the fair share splits.
		ChannelMbps  *int64       `json:"channel_mbps,omitempty" minimum:"1" maximum:"100000" doc:"Ширина канала ноды, Мбит/с в каждую сторону"`
		HTTPRedirect *bool        `json:"http_redirect,omitempty" doc:"Отвечать на HTTP (порт 80) редиректом 301 на https; не для ноды панели"`
		SNIRouter    *bool        `json:"sni_router,omitempty" doc:"SNI-роутер на 443: подключения с отметкой «через общий 443» слушают на loopback за ним"`
		SNIByKey     *bool        `json:"sni_by_key,omitempty" doc:"Протоколы REALITY за общим 443 могут делить одно имя: нода узнаёт клиента каждого по его ключу"`
		FrontPage    *string      `json:"front_page,omitempty" enum:",maintenance,cats,custom" doc:"Заглушка для посторонних: протоколы с XHTTP, WebSocket или gRPC отдают её на чужие запросы вместо пустого 404, общий порт 443 — на домене ноды и на запросах без имени (сертификат ноды, TLS 1.2+, HSTS); пусто — нет"`
		InAuto       *bool        `json:"in_auto,omitempty" doc:"Серверы ноды в «Авто» подписки; false — только в списке и группе страны"`
		Billing      *NodeBilling `json:"billing,omitempty" doc:"Учёт сервера у хостера, целиком"`
		// The node's API for the panel alone, and the networks added to the panel's own.
		APILockdown *bool     `json:"api_lockdown,omitempty" doc:"API ноды только с адресов панели; не для ноды панели"`
		APIAllow    *[]string `json:"api_allow,omitempty" maxItems:"16" doc:"Ещё сети или адреса (203.0.113.5, 198.51.100.0/24), с которых панель ходит к ноде"`
		// What the node's users reach on its server's own addresses, past the server's firewall.
		OwnPorts       *[]int    `json:"own_ports,omitempty" maxItems:"16" doc:"Порты адреса самого сервера, которые открыть клиентам этой ноды, например свой DNS; файрвол сервера такие подключения не закрывает. Весь список целиком; пустой убирает все"`
		Tags           *[]string `json:"tags,omitempty" maxItems:"20" doc:"Метки ноды целиком; пустой список снимает все"`
		Mode           *string   `json:"mode,omitempty" enum:"auto,manual,expert" doc:"Режим ноды: auto, manual или expert"`
		CreateDefaults *bool     `json:"create_defaults,omitempty" doc:"Досоздать недостающие подключения по умолчанию (для режима auto)"`
		ClearDefaults  *bool     `json:"clear_defaults,omitempty" doc:"Удалить незанятые тарифными ограничениями подключения по умолчанию"`
		// The node's network: its IPv6 address for the other nodes' cascades, the way its
		// traffic leaves for the internet, the country of its server.
		IPv6Host        *string `json:"ipv6_host,omitempty" maxLength:"64" doc:"Публичный IPv6-адрес ноды для каскадов других нод, например 2a01:4f8::1; пусто — найденный нодой"`
		EgressIPVersion *string `json:"egress_ip_version,omitempty" enum:",dual,ipv4,ipv6,ipv4-prefer,ipv6-prefer" doc:"Как трафик клиентов уходит с ноды в интернет; пусто или dual — как решит система"`
		Country         *string `json:"country,omitempty" maxLength:"16" doc:"Страна сервера ноды, код ISO из двух букв (NL, DE); пусто — не задана"`
		// CustomFields are values of the admin's own fields of nodes, by key.
		CustomFields map[string]string `json:"custom_fields,omitempty" maxProperties:"30" doc:"Значения своих полей по ключу, только названные; пустая строка стирает значение"`
	}
}

type listNodesInput struct {
	Tag string `query:"tag" maxLength:"100" doc:"Только ноды с этой меткой (без учёта регистра)"`
}

type nodeIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type orderNodesInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"1000" doc:"Все ноды панели, каждая один раз. Их серверы встают в подписках блоками в этом порядке, серверы одной ноды — как шли"`
	}
}

func (h *handlers) registerNodes() {
	huma.Register(h.api, huma.Operation{OperationID: "list-nodes", Method: http.MethodGet, Path: "/api/v1/nodes", Summary: "Ноды", Tags: []string{"node"}}, h.listNodes)
	huma.Register(h.api, huma.Operation{OperationID: "create-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes", Summary: "Добавить ноду", Tags: []string{"node"}, DefaultStatus: http.StatusCreated}, h.createNode)
	huma.Register(h.api, huma.Operation{OperationID: "update-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPatch, Path: "/api/v1/nodes/{id}", Summary: "Изменить ноду", Tags: []string{"node"}}, h.updateNode)
	huma.Register(h.api, huma.Operation{OperationID: "rekey-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes/{id}/key", Summary: "Выпустить новый ключ ноды (старый перестаёт работать)", Tags: []string{"node"}}, h.rekeyNode)
	huma.Register(h.api, huma.Operation{OperationID: "seed-node-defaults", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes/{id}/defaults", Summary: "Досоздать подключения по умолчанию на ноде", Tags: []string{"node"}}, h.seedNodeDefaults)
	huma.Register(h.api, huma.Operation{OperationID: "order-nodes", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPut, Path: "/api/v1/nodes/order", Summary: "Порядок нод в подписке", Tags: []string{"node"}, DefaultStatus: http.StatusNoContent}, h.orderNodes)
	huma.Register(h.api, huma.Operation{OperationID: "delete-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodDelete, Path: "/api/v1/nodes/{id}", Summary: "Удалить ноду", Tags: []string{"node"}, DefaultStatus: http.StatusNoContent}, h.deleteNode)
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

func (h *handlers) viewNode(ctx context.Context, n db.Node, inbounds []db.Inbound) NodeInfo {
	nodeInbounds := domain.NodeInbounds(inbounds, n.ID)
	mode := n.Mode
	if mode == "" {
		mode = domain.NodeModeAuto
	}
	v := NodeInfo{ID: n.ID, Name: n.Name, PublicName: n.PublicName, Local: n.Address == "", Address: n.Address, Host: domain.NodeHost(n), ServerHost: n.PublicHost, Domain: n.Domain,
		Tags: domain.DecodeTags(n.Tags), Mode: mode, MissingDefaults: domain.MissingDefaultPresets(nodeInbounds), Enabled: n.Enabled != 0, Inbounds: len(nodeInbounds), Status: "unknown",
		FairShare: n.FairShare != 0, ChannelMbps: store.Int64Ptr(n.ChannelMbps), BalanceGroup: n.BalanceGroup, Capacity: store.Int64Ptr(n.Capacity),
		HTTPRedirect: n.HttpRedirect != 0, SNIRouter: n.SniRouter != 0, SNIByKey: n.SniByKey != 0, FrontPage: n.FrontPage, InAuto: n.NoAuto == 0, APILockdown: n.ApiLockdown != 0, APIAllow: n.ApiAllow,
		CustomFields: map[string]string{}}
	if v.APIAllow == nil {
		v.APIAllow = []string{}
	}
	v.OwnPorts = make([]int, 0, len(n.OwnPorts))
	for _, p := range n.OwnPorts {
		v.OwnPorts = append(v.OwnPorts, int(p))
	}
	h.nodeBilling(&v, n)
	v.Cascade = []CascadeConns{}
	if v.Local {
		// The panel's own node is reached at the panel's address.
		ep, _ := h.d.Settings.Endpoint(ctx)
		v.Host = ep.Host
		v.Domain, _ = h.d.Settings.String(ctx, settings.KeyDomain)
	}
	v.SelfSteal = v.Local && v.Domain != "" || domain.OwnName(n) != ""
	ipv6 := h.nodeIPv6(n)
	v.IPv6Host, v.IPv6Detected, v.IPv6OK = ipv6.Host, ipv6.Detected, ipv6.OK
	v.EgressIPVersion, v.Country = n.EgressIpVersion, n.Country
	v.Certificate = h.nodeCertView(n.ID, v.Host)
	v.TLS = h.nodeTLSView(ctx, n)
	if h.d.Nodes != nil {
		h.nodeHealthView(ctx, &v, n.ID)
	}
	return v
}

// nodeHealthView fills in how node id answered the panel's last check, if it was checked.
func (h *handlers) nodeHealthView(ctx context.Context, v *NodeInfo, id int64) {
	hv, ok := h.d.Nodes.Health(id)
	if !ok || hv.CheckedAt.IsZero() {
		return
	}
	t := hv.CheckedAt
	v.CheckedAt = &t
	if !hv.LastOK.IsZero() {
		last := hv.LastOK
		v.LastOKAt = &last
	}
	if hello, ok := h.d.Nodes.Hello(id); ok {
		v.Hello = helloView(hello)
	}
	if !hv.OK {
		v.Status, v.Error, v.ErrorCode, v.ErrorParams = "error", hv.Error, hv.Code, hv.Params
		if !hv.Since.IsZero() {
			since := hv.Since
			v.ErrorSince = &since
		}
		return
	}
	if hv.Skew != nil {
		s := int64(math.Round(hv.Skew.Seconds()))
		v.ClockSkew = &s
	}
	v.Status, v.Version, v.Conns = "ok", hv.Health.Version, hv.Health.Conns
	v.Cascade = cascadeConns(hv.Relay)
	v.CPUPercent, v.MemUsed, v.MemTotal = hv.Health.System.CPUPercent, hv.Health.System.MemUsed, hv.Health.System.MemTotal
	if p := hv.Health.System.ProcCPUPercent; p > 0 {
		v.ProcCPU = &p
	}
	for _, l := range hv.Listeners {
		v.Listeners++
		if l.OK {
			v.ListenersOK++
		}
	}
	nodeHealthErrors(v, hv)
	h.nodeUpdateView(ctx, v, nodeupdate.Reported(hv.Health.Update))
}

// nodeHealthErrors fills in why the node could not do what it was told: close its API, take
// port 80 or 443, or serve its own site.
func nodeHealthErrors(v *NodeInfo, hv nodesync.HealthView) {
	if l := hv.Health.APILock; v.APILockdown && !v.Local && l != nil && !l.OK {
		v.APILockError = l.Error
	}
	if r := hv.Health.Redirect; v.HTTPRedirect && r != nil && !r.OK {
		v.RedirectError = r.Error
	}
	if r := hv.Health.Router; v.SNIRouter && r != nil && !r.OK {
		v.RouterError = r.Error
	}
	if s := hv.Health.SelfSteal; s != nil && !s.OK {
		v.SelfStealError = s.Error
	}
}

func (h *handlers) listNodes(ctx context.Context, in *listNodesInput) (*nodesOutput, error) {
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	inbounds, err := h.d.Store.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	day, err := h.nodeBytes(ctx, "24h")
	if err != nil {
		return nil, err
	}
	fields, err := nodeFields(ctx, h.d.Store.Q)
	if err != nil {
		return nil, err
	}
	out := &nodesOutput{Body: make([]NodeInfo, 0, len(nodes))}
	for _, n := range nodes {
		if in.Tag != "" && !domain.HasTag(n.Tags, in.Tag) {
			continue
		}
		v := h.viewNode(ctx, n, inbounds)
		v.Traffic24h, v.Cascade24h = day[n.ID].users.Up+day[n.ID].users.Down, day[n.ID].relay.Up+day[n.ID].relay.Down
		v.CustomFields = fieldsOrEmpty(fields[n.ID])
		if err := h.vpsTraffic(ctx, &v, n); err != nil {
			return nil, err
		}
		out.Body = append(out.Body, v)
	}
	return out, nil
}

// CascadeConns is how many connections one source node's cascade holds open through the node.
type CascadeConns struct {
	NodeID int64 `json:"node_id"`
	Conns  int   `json:"conns"`
}

// cascadeConns are the relay's open connections by source node (HealthView.Relay), the
// smallest id first; a name that is no relay user's is left out.
func cascadeConns(relay map[string]int) []CascadeConns {
	out := []CascadeConns{}
	for name, n := range relay {
		if id, ok := domain.RelaySource(name); ok && n > 0 {
			out = append(out, CascadeConns{NodeID: id, Conns: n})
		}
	}
	slices.SortFunc(out, func(a, b CascadeConns) int { return cmp.Compare(a.NodeID, b.NodeID) })
	return out
}

func (h *handlers) createNode(ctx context.Context, in *createNodeInput) (*nodeKeyOutput, error) {
	if h.d.PanelCert == nil {
		return nil, huma.Error409Conflict("nodes_disabled")
	}
	b := in.Body
	panel, err := h.d.PanelCert()
	if err != nil {
		return nil, err
	}
	rules, err := h.nodeRules(ctx)
	if err != nil {
		return nil, err
	}
	n, key, err := domain.AddNode(ctx, h.d.Store, panel, domain.NodeInput{Name: b.Name, Host: b.Host, Domain: b.Domain, APIPort: b.APIPort, Mode: b.Mode, Tags: b.Tags, PanelURL: h.panelURL(ctx), Rules: rules}, h.d.Now())
	if err != nil {
		return nil, h.nodeErr(err)
	}
	h.forgetNode(n.ID)
	h.nodesChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node.create", "node", strconv.FormatInt(n.ID, 10), map[string]any{"name": n.Name, "address": n.Address})
	inbounds, err := h.d.Store.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	out := &nodeKeyOutput{}
	out.Body.Node, out.Body.Key, out.Body.Command = h.viewNode(ctx, n, inbounds), key, release.JoinCommand(key)
	return out, nil
}

// panelURL is where a node's hello goes: the panel's own address and port ("" while the
// panel has no address).
func (h *handlers) panelURL(ctx context.Context) string {
	ep, err := h.d.Settings.Endpoint(ctx)
	if err != nil {
		return ""
	}
	return ep.URL()
}

func (h *handlers) getNode(ctx context.Context, id int64) (db.Node, error) {
	n, err := h.d.Store.Q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return n, huma.Error404NotFound("not_found")
	}
	return n, err
}

func (h *handlers) updateNode(ctx context.Context, in *patchNodeInput) (*nodeInfoOutput, error) {
	b := in.Body
	if err := h.mayChangeNodeReach(ctx, in); err != nil {
		return nil, err
	}
	var billing *domain.NodeBilling
	if b.Billing != nil {
		v, err := billingIn(*b.Billing)
		if err != nil {
			return nil, err
		}
		billing = &v
	}
	fields, err := checkFieldValues(ctx, h.d.Store.Q, "node", b.CustomFields)
	if err != nil {
		return nil, err
	}
	// Only the own fields: nothing the node carries changes, so nothing is told to the nodes.
	rest := b
	rest.CustomFields = nil
	if reflect.ValueOf(rest).IsZero() && b.CustomFields != nil {
		return h.updateNodeFields(ctx, in.ID, b.CustomFields, fields)
	}
	n, err := h.patchNode(ctx, in, billing)
	if err != nil {
		return nil, err
	}
	// The node's change is stored: it is told and audited before the defaults it asks for,
	// which may fail on their own.
	h.nodesChanged()
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node.update", "node", strconv.FormatInt(n.ID, 10), nodeUpdateAudit(n, b.CustomFields))
	create := b.CreateDefaults != nil && *b.CreateDefaults && n.Mode == domain.NodeModeAuto
	if err := h.nodeDefaults(ctx, n.ID, create, b.ClearDefaults != nil && *b.ClearDefaults); err != nil {
		return nil, err
	}
	// The node's change is stored and told already; its fields come after it.
	if len(fields) > 0 {
		if err := h.d.Store.Tx(ctx, func(q *db.Queries) error { return setNodeFields(ctx, q, n.ID, fields) }); err != nil {
			return nil, err
		}
	}
	return h.nodeInfo(ctx, n.ID)
}

// mayChangeNodeReach refuses a support operator a change of where the node is reached
// (changedReach): the admin's alone, or an operator's in the extended mode (requireSession).
// The form sends those fields as they are, so only a change is refused.
func (h *handlers) mayChangeNodeReach(ctx context.Context, in *patchNodeInput) error {
	b := in.Body
	if _, ok := supportGrantOf(ctx); !ok || (b.Host == nil && b.Domain == nil && b.OwnPorts == nil && b.IPv6Host == nil) {
		return nil
	}
	cur, err := h.d.Store.Q.GetNode(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return huma.Error404NotFound("not_found")
	}
	if err != nil {
		return err
	}
	for _, field := range changedReach(in, cur) {
		if err := requireSession(ctx, field); err != nil {
			return err
		}
	}
	return nil
}

// changedReach names the fields of the patch that change where node cur is reached: its
// address and domain are where its clients go, its IPv6 address where the other nodes'
// cascades go, and its open ports what they reach on the server itself.
func changedReach(in *patchNodeInput, cur db.Node) []string {
	b := in.Body
	var fields []string
	if b.Host != nil && strings.TrimSpace(*b.Host) != cur.PublicHost {
		fields = append(fields, "host")
	}
	if b.Domain != nil && strings.TrimSpace(*b.Domain) != cur.Domain {
		fields = append(fields, "domain")
	}
	if b.OwnPorts != nil {
		if ports, err := domain.NormalizeOwnPorts(*b.OwnPorts); err != nil || !slices.Equal(ports, cur.OwnPorts) {
			fields = append(fields, "own_ports")
		}
	}
	if b.IPv6Host != nil {
		if host, err := domain.NormalizeIPv6Host(*b.IPv6Host); err != nil || host != cur.Ipv6Host {
			fields = append(fields, "ipv6_host")
		}
	}
	return fields
}

// updateNodeFields stores the admin's own fields of node id alone: nothing the node carries
// changes, so nothing is told to the nodes. given are the fields as the request named them.
func (h *handlers) updateNodeFields(ctx context.Context, id int64, given map[string]string, fields []fieldChange) (*nodeInfoOutput, error) {
	if _, err := h.getNode(ctx, id); err != nil {
		return nil, err
	}
	if err := h.d.Store.Tx(ctx, func(q *db.Queries) error { return setNodeFields(ctx, q, id, fields) }); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node.update", "node", strconv.FormatInt(id, 10), map[string]any{"custom_fields": slices.Sorted(maps.Keys(given))})
	return h.nodeInfo(ctx, id)
}

// patchNode stores the change of the node, checked by the node's rules, and lets the node's
// own site follow a new domain.
func (h *handlers) patchNode(ctx context.Context, in *patchNodeInput, billing *domain.NodeBilling) (db.Node, error) {
	b := in.Body
	rules, err := h.nodeRules(ctx)
	if err != nil {
		return db.Node{}, err
	}
	if err := h.checkEgress(ctx, in.ID, b.EgressIPVersion); err != nil {
		return db.Node{}, err
	}
	formerDomain := ""
	if b.Domain != nil {
		cur, err := h.getNode(ctx, in.ID)
		if err != nil {
			return db.Node{}, err
		}
		formerDomain = cur.Domain
	}
	n, err := domain.UpdateNode(ctx, h.d.Store, in.ID, domain.NodePatch{Name: b.Name, PublicName: b.PublicName, Host: b.Host, Domain: b.Domain,
		Enabled: b.Enabled, FairShare: b.FairShare, ChannelMbps: b.ChannelMbps, HTTPRedirect: b.HTTPRedirect, SNIRouter: b.SNIRouter, SNIByKey: b.SNIByKey, FrontPage: b.FrontPage, InAuto: b.InAuto, Billing: billing, APILockdown: b.APILockdown, APIAllow: b.APIAllow, OwnPorts: b.OwnPorts, Tags: b.Tags, Mode: b.Mode,
		IPv6Host: b.IPv6Host, EgressIPVersion: b.EgressIPVersion, Country: b.Country, Rules: rules}, h.d.Now())
	if err != nil {
		return db.Node{}, h.nodeErr(err)
	}
	h.followNodeDomain(ctx, n, formerDomain)
	return n, nil
}

// nodeUpdateAudit is what the audit log keeps of a change of node n; customFields are the
// admin's own fields the request named.
func nodeUpdateAudit(n db.Node, customFields map[string]string) map[string]any {
	return map[string]any{"name": n.Name, "mode": n.Mode, "public_name": n.PublicName, "enabled": n.Enabled != 0,
		"fair_share": n.FairShare != 0, "channel_mbps": n.ChannelMbps.Int64, "http_redirect": n.HttpRedirect != 0, "sni_router": n.SniRouter != 0, "sni_by_key": n.SniByKey != 0, "front_page": n.FrontPage, "in_auto": n.NoAuto == 0, "api_lockdown": n.ApiLockdown != 0, "api_allow": n.ApiAllow, "own_ports": n.OwnPorts, "tags": domain.DecodeTags(n.Tags),
		"billing": billingView(domain.BillingOf(n)), "custom_fields": slices.Sorted(maps.Keys(customFields)), "ipv6_host": n.Ipv6Host, "egress_ip_version": n.EgressIpVersion, "country": n.Country}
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
	return err
}

// nodeRules are what a node's name and domain are checked against: the subscription's
// groups, and public DNS.
func (h *handlers) nodeRules(ctx context.Context) (domain.NodeRules, error) {
	g, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return domain.NodeRules{}, err
	}
	return domain.NodeRules{Name: g.CheckName, DNS: h.d.DNS}, nil
}

// nodeErr says what the rules of a node refused the way the UI reads it; an error that is
// none of theirs comes back as it is.
func (h *handlers) nodeErr(err error) error {
	var name *domain.NameError
	switch {
	case errors.As(err, &name):
		return fieldErr("body.name", name.Code)
	case errors.Is(err, domain.ErrUnknownNode):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, domain.ErrLocalNode):
		// The panel's own node follows the panel's address in the settings.
		return refusal("local_node")
	case errors.Is(err, domain.ErrChannelRequired):
		return fieldErr("body.channel_mbps", "channel_required")
	case errors.Is(err, domain.ErrLocalLockdown):
		// The panel reaches its own node over the socket: there is no API port to close.
		return refusal("local_node_lockdown")
	case errors.Is(err, domain.ErrManyAPIAllow):
		return fieldErr("body.api_allow", "api_allow_many")
	case errors.Is(err, domain.ErrManyOwnPorts):
		return fieldErr("body.own_ports", "own_ports_many")
	case errors.Is(err, domain.ErrBadNodeMode):
		return fieldErr("body.mode", "bad_node_mode")
	case errors.Is(err, domain.ErrIPv6Host):
		return fieldErr("body.ipv6_host", "ipv6_host_invalid")
	case errors.Is(err, domain.ErrIPVersion):
		return fieldErr("body.egress_ip_version", "ip_version_invalid")
	case errors.Is(err, domain.ErrCountry):
		return fieldErr("body.country", "country_invalid")
	}
	if fe, ok := fieldFromDomain(err); ok {
		return fe
	}
	var bad *domain.APIAllowError
	if errors.As(err, &bad) {
		return fieldErrValue("body.api_allow", "api_allow_invalid", bad.Value)
	}
	var badPort *domain.OwnPortError
	if errors.As(err, &badPort) {
		return fieldErrValue("body.own_ports", "own_port_invalid", badPort.Value)
	}
	return h.nodeAddressErr(err)
}

// nodeAddressErr says what was refused of the node's address and domain; an error that is
// none of theirs comes back as it is.
func (h *handlers) nodeAddressErr(err error) error {
	var details []error
	if errors.Is(err, domain.ErrBadHost) {
		details = append(details, fieldDetail("body.host", "public_host_invalid", nil))
	}
	if errors.Is(err, domain.ErrBadDomain) {
		details = append(details, fieldDetail("body.domain", "domain_invalid", nil))
	}
	var dom *domain.DomainError
	if errors.As(err, &dom) {
		details = append(details, h.domainDetail("body.domain", dom))
	}
	if len(details) > 0 {
		return fieldErrs(details...)
	}
	return err
}

// nodeInfo is one node as the Nodes page shows it.
func (h *handlers) nodeInfo(ctx context.Context, id int64) (*nodeInfoOutput, error) {
	n, err := h.getNode(ctx, id)
	if err != nil {
		return nil, err
	}
	inbounds, err := h.d.Store.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	day, err := h.nodeBytes(ctx, "24h")
	if err != nil {
		return nil, err
	}
	v := h.viewNode(ctx, n, inbounds)
	v.Traffic24h, v.Cascade24h = day[n.ID].users.Up+day[n.ID].users.Down, day[n.ID].relay.Up+day[n.ID].relay.Down
	fields, err := nodeFields(ctx, h.d.Store.Q)
	if err != nil {
		return nil, err
	}
	v.CustomFields = fieldsOrEmpty(fields[n.ID])
	if err := h.vpsTraffic(ctx, &v, n); err != nil {
		return nil, err
	}
	return &nodeInfoOutput{Body: v}, nil
}

func (h *handlers) rekeyNode(ctx context.Context, in *nodeIDInput) (*nodeKeyOutput, error) {
	if h.d.PanelCert == nil {
		return nil, huma.Error409Conflict("nodes_disabled")
	}
	panel, err := h.d.PanelCert()
	if err != nil {
		return nil, err
	}
	key, err := domain.RekeyNode(ctx, h.d.Store, panel, in.ID, h.panelURL(ctx), h.d.Now())
	switch {
	case errors.Is(err, domain.ErrUnknownNode):
		return nil, huma.Error404NotFound("not_found")
	case errors.Is(err, domain.ErrLocalNode):
		return nil, huma.Error409Conflict("local_node")
	case err != nil:
		return nil, err
	}
	h.nodesChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node.rekey", "node", strconv.FormatInt(in.ID, 10), nil)
	n, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	inbounds, err := h.d.Store.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	out := &nodeKeyOutput{}
	out.Body.Node, out.Body.Key, out.Body.Command = h.viewNode(ctx, n, inbounds), key, release.JoinCommand(key)
	if out.Body.Node.CustomFields, err = nodeFieldsOf(ctx, h.d.Store.Q, n.ID); err != nil {
		return nil, err
	}
	return out, nil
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

func (h *handlers) deleteNode(ctx context.Context, in *nodeIDInput) (*struct{}, error) {
	n, err := h.getNode(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if n.Address == "" {
		return nil, huma.Error409Conflict("local_node")
	}
	var moved []domain.MovedExit
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		moved, err = h.deleteNodeOn(ctx, q, n.ID)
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
	h.audit(ctx, sessionOf(ctx).AdminID, "node.delete", "node", strconv.FormatInt(n.ID, 10), map[string]any{"name": n.Name, "exits_moved": moved})
	return nil, nil
}

// deleteNodeOn deletes node id on q's transaction once nothing needs it; it returns the exits
// it moved off the node.
func (h *handlers) deleteNodeOn(ctx context.Context, q *db.Queries, id int64) ([]domain.MovedExit, error) {
	// The server's routing does not move on by itself: its rules and groups that name the
	// node go first, by the admin's hand, before anything here changes.
	if err := routingUnused(ctx, q, id); err != nil {
		return nil, err
	}
	// What went out through the node goes through another one, or straight out: the
	// cascade does not keep the node from going.
	moved, err := domain.MoveExits(ctx, q, id, h.d.Now(), h.hostOf)
	if err != nil {
		return nil, err
	}
	if err := h.nodeUnused(ctx, q, id); err != nil {
		return nil, err
	}
	if err := h.dropNodeInbounds(ctx, q, id); err != nil {
		return nil, err
	}
	if err := q.DeleteNode(ctx, id); err != nil {
		return nil, err
	}
	if err := forgetBotRoute(ctx, q, id); err != nil {
		return nil, err
	}
	return moved, q.DeleteNodeStateOf(ctx, strconv.FormatInt(id, 10))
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
