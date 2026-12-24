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
	"mikan/internal/panel/model"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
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
	SelfSteal      bool   `json:"self_steal" doc:"Протоколы REALITY ноды могут маскироваться под её собственный домен: нода сама отдаёт сайт с сертификатом домена (у ноды панели это панель). У удалённой ноды появляется, когда у неё есть домен с публичным сертификатом и версия 0.5.3.0 (или бета от 0.5.2.1-rc.16)"`
	SelfStealError string `json:"self_steal_error,omitempty" doc:"Почему нода не смогла запустить свой сайт на loopback: порт занят другой программой"`
	// The node's IPv6 for the cascades of other nodes: the admin's address, the one the node
	// found and whether the internet answered it over IPv6; how its traffic leaves for the
	// internet; the country of its server.
	IPv6Host        string `json:"ipv6_host" doc:"IPv6-адрес ноды, заданный админом: на него идут каскады других нод по IPv6; пусто — найденный нодой"`
	IPv6Detected    string `json:"ipv6_detected" doc:"Публичный IPv6-адрес, который нода нашла у себя; пусто — нет или нода старше 0.5.3.0 (или бета до 0.5.2.1-rc.16)"`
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
		Command string   `json:"command" doc:"Команда установки на сервере ноды; ключа в ней нет: установщик спросит его сам"`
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

func (h *handlers) registerNodes() {
	huma.Register(h.api, huma.Operation{OperationID: "list-nodes", Method: http.MethodGet, Path: "/api/v1/nodes", Summary: "Ноды", Tags: []string{"node"}}, h.listNodes)
	huma.Register(h.api, huma.Operation{OperationID: "create-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes", Summary: "Добавить ноду", Tags: []string{"node"}, DefaultStatus: http.StatusCreated}, h.createNode)
	huma.Register(h.api, huma.Operation{OperationID: "update-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPatch, Path: "/api/v1/nodes/{id}", Summary: "Изменить ноду", Tags: []string{"node"}}, h.updateNode)
	huma.Register(h.api, huma.Operation{OperationID: "rekey-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes/{id}/key", Summary: "Выпустить новый ключ ноды (старый перестаёт работать)", Tags: []string{"node"}}, h.rekeyNode)
	huma.Register(h.api, huma.Operation{OperationID: "seed-node-defaults", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes/{id}/defaults", Summary: "Досоздать подключения по умолчанию на ноде", Tags: []string{"node"}}, h.seedNodeDefaults)
	huma.Register(h.api, huma.Operation{OperationID: "order-nodes", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPut, Path: "/api/v1/nodes/order", Summary: "Порядок нод в подписке", Tags: []string{"node"}, DefaultStatus: http.StatusNoContent}, h.orderNodes)
	huma.Register(h.api, huma.Operation{OperationID: "bulk-nodes", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/nodes/bulk", Summary: "Массовое действие с нодами", Tags: []string{"node"}}, h.bulkNodes)
	huma.Register(h.api, huma.Operation{OperationID: "delete-node", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodDelete, Path: "/api/v1/nodes/{id}", Summary: "Удалить ноду", Tags: []string{"node"}, DefaultStatus: http.StatusNoContent}, h.deleteNode)
}

func (h *handlers) viewNode(ctx context.Context, n db.Node, inbounds []db.Inbound) NodeInfo {
	nodeInbounds := domain.NodeInbounds(inbounds, n.ID)
	mode := n.Mode
	if mode == "" {
		mode = domain.NodeModeAuto
	}
	v := NodeInfo{ID: n.ID, Name: n.Name, PublicName: n.PublicName, Local: n.Address == "", Address: n.Address, Host: domain.NodeHost(n), ServerHost: n.PublicHost, Domain: n.Domain,
		Tags: model.DecodeTags(n.Tags), Mode: mode, MissingDefaults: domain.MissingDefaultPresets(nodeInbounds), Enabled: n.Enabled != 0, Inbounds: len(nodeInbounds), Status: "unknown",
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
	out.Body.Node, out.Body.Key, out.Body.Command = h.viewNode(ctx, n, inbounds), key, release.NodeJoinCommand(h.d.Version)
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
	fields, err := checkFieldValues(ctx, h.d.Store.Q, "node", b.CustomFields, nil)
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
func (h *handlers) updateNodeFields(ctx context.Context, id int64, given map[string]string, fields []domain.FieldChange) (*nodeInfoOutput, error) {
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
		"fair_share": n.FairShare != 0, "channel_mbps": n.ChannelMbps.Int64, "http_redirect": n.HttpRedirect != 0, "sni_router": n.SniRouter != 0, "sni_by_key": n.SniByKey != 0, "front_page": n.FrontPage, "in_auto": n.NoAuto == 0, "api_lockdown": n.ApiLockdown != 0, "api_allow": n.ApiAllow, "own_ports": n.OwnPorts, "tags": model.DecodeTags(n.Tags),
		"billing": billingView(domain.BillingOf(n)), "custom_fields": slices.Sorted(maps.Keys(customFields)), "ipv6_host": n.Ipv6Host, "egress_ip_version": n.EgressIpVersion, "country": n.Country}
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

// noLocalNode refuses what would go to the panel's own node on a panel installed without one
// (MIKAN_LOCAL_NODE=off): another node is to be named.
func noLocalNode() error {
	return huma.Error409Conflict("no_local_node")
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
	out.Body.Node, out.Body.Key, out.Body.Command = h.viewNode(ctx, n, inbounds), key, release.NodeJoinCommand(h.d.Version)
	if out.Body.Node.CustomFields, err = nodeFieldsOf(ctx, h.d.Store.Q, n.ID); err != nil {
		return nil, err
	}
	return out, nil
}
