package api

import (
	"context"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// An inbound's hosts: the addresses and names clients get it under, besides its default one.

// HostView is one place clients reach an inbound at. The default host (default: true) is
// the client endpoint of the inbound (InboundView.client): subscriptions use it, and
// changing one changes the other. Every other host is one more proxy of the inbound in the
// subscriptions, in their order. A host has no TLS fingerprint of its own: clients send the
// inbound's (InboundView.fingerprint) at every one of them.
type HostView struct {
	ID          int64  `json:"id"`
	Default     bool   `json:"default" doc:"Адрес по умолчанию: тот же, что client подключения; удаляется только с подключением"`
	Address     string `json:"address" doc:"Адрес для клиентов; пусто — адрес ноды"`
	Port        int    `json:"port" doc:"Порт для клиентов; 0 — порт подключения"`
	SNI         string `json:"sni" doc:"SNI для клиентов; пусто — как обычно"`
	Host        string `json:"host" doc:"HTTP Host у клиентов (WebSocket, XHTTP); пусто — как на сервере"`
	Fingerprint string `json:"fingerprint" deprecated:"true" doc:"Устарело: своего отпечатка у адреса нет. Здесь отпечаток подключения (fingerprint подключения), одинаковый у всех его адресов; пусто — общий из настроек"`
	// The host's own fields: the default host has them too, and they are not the template's.
	ALPN      []string `json:"alpn" doc:"ALPN, который предлагают клиенты, по порядку: h3, h2, http/1.1; пусто — как в приложении"`
	IPVersion string   `json:"ip_version" doc:"Как клиенты доходят до адреса: ipv4, ipv6, ipv4-prefer, ipv6-prefer; пусто — как в приложении"`
	Mux       HostMux  `json:"mux" doc:"Мультиплексирование соединений (sing-mux)"`
	CDN       bool     `json:"cdn" doc:"Перед адресом CDN со своим сертификатом: самоподписанный сертификат ноды клиентам не закрепляется"`
	Fragment  string   `json:"fragment" doc:"Как клиенты дробят TLS ClientHello: record — на TLS-записи одним пакетом, tcp — каждую запись отдельным TCP-пакетом с паузой, off — не дробят; пусто — как в настройках (tls_fragment)"`
	Name      string   `json:"name" doc:"Имя в подписке, с переменными заголовка ({days}, {left}…) для каждого пользователя; пусто — имя подключения"`
	Addresses []string `json:"addresses" doc:"Ещё адреса: каждый клиент получает один из address и этих, всегда один и тот же"`
	SNIs      []string `json:"snis" doc:"Ещё SNI: каждый клиент получает одно из sni и этих, всегда одно и то же"`
	States    []string `json:"states" enum:"active,limited,expired,disabled" doc:"Кому адрес выдаётся по статусу подписки (истекающая — активная); пусто — всем"`
	Trial     string   `json:"trial" doc:"only — только пробным, never — всем, кроме пробных; пусто — всем"`
	GroupMode string   `json:"group_mode" doc:"Кому адрес выдаётся по группе клиента: only — только клиентам групп groups, never — всем, кроме них; пусто — всем"`
	Groups    []int64  `json:"groups" doc:"Группы для group_mode, по id; при only без групп (все удалены) адрес не выдаётся никому"`
	SectionID int64    `json:"section_id" doc:"Раздел, в котором сервер у клиентов (id); 0: без раздела"`
}

// HostMux is the multiplexing of a host's clients: sing-mux, over one connection of the
// protocol.
type HostMux struct {
	Enabled  bool   `json:"enabled" doc:"Включено: VLESS, Trojan и Shadowsocks, не XHTTP и не Vision"`
	Protocol string `json:"protocol" maxLength:"16" doc:"smux, yamux или h2mux; пусто — как в приложении"`
	Padding  bool   `json:"padding" doc:"Дополнять кадры случайными данными"`
}

// HostInput is a host as it is saved: every field at once. The host's own fields may be
// left out, as before they were: then they are empty.
type HostInput struct {
	Address     string   `json:"address" maxLength:"253" doc:"Адрес для клиентов; пусто — адрес ноды"`
	Port        int      `json:"port" minimum:"0" maximum:"65535" doc:"Порт для клиентов; 0 — порт подключения"`
	SNI         string   `json:"sni" maxLength:"253" doc:"SNI для клиентов; пусто — как обычно. Не у REALITY: там имя задаёт сайт маскировки"`
	Host        string   `json:"host" maxLength:"253" doc:"HTTP Host у клиентов: VLESS и Trojan по WebSocket и XHTTP; пусто — как на сервере"`
	Fingerprint string   `json:"fingerprint,omitempty" maxLength:"32" deprecated:"true" doc:"Устарело и не используется: своего отпечатка у адреса нет, клиенты получают отпечаток подключения (fingerprint подключения), а без него общий из настроек"`
	ALPN        []string `json:"alpn,omitempty" maxItems:"3" doc:"ALPN у клиентов, по порядку: h3, h2, http/1.1. Только с TLS: на сертификате ноды и у QUIC-протоколов; пусто — как в приложении"`
	IPVersion   string   `json:"ip_version,omitempty" maxLength:"16" doc:"Как клиенты доходят до адреса: ipv4, ipv6, ipv4-prefer, ipv6-prefer; пусто — как в приложении"`
	Mux         HostMux  `json:"mux,omitempty" doc:"Мультиплексирование соединений (sing-mux): VLESS, Trojan и Shadowsocks, не XHTTP и не Vision; выключенное не хранит протокол и padding"`
	CDN         bool     `json:"cdn,omitempty" doc:"Перед адресом CDN со своим сертификатом: VLESS и Trojan на сертификате ноды по XHTTP, WebSocket или gRPC"`
	Fragment    string   `json:"fragment,omitempty" maxLength:"8" doc:"Дробить TLS ClientHello клиентов: record — на TLS-записи одним пакетом, tcp — каждую запись отдельным TCP-пакетом с паузой (надёжнее против DPI, медленнее), off — не дробить; пусто — как в настройках (tls_fragment). VLESS, Trojan и AnyTLS на сертификате ноды или REALITY; получают конфиги Xray (Happ, INCY), sing-box (кроме REALITY) и Clash-приложения, чьё ядро понимает fragment-opts (ClashFest, SlothClash с 0.10.1, ядро Citrus с 1.0.0-beta.4: Mikan, Kabosu)"`
	Name        string   `json:"name,omitempty" maxLength:"48" doc:"Имя в подписке; можно с переменными заголовка: «🇳🇱 NL · осталось {left}». Пусто — имя подключения, у доп. адресов с номером"`
	Addresses   []string `json:"addresses,omitempty" maxItems:"16" doc:"Ещё адреса для клиентов: каждый получает один из address и этих, всегда один и тот же (по токену подписки); пустой address среди них — адрес ноды"`
	SNIs        []string `json:"snis,omitempty" maxItems:"16" doc:"Ещё SNI: каждый клиент получает одно из sni и этих, всегда одно и то же; только где можно задать sni"`
	States      []string `json:"states,omitempty" maxItems:"4" enum:"active,limited,expired,disabled" doc:"Выдавать адрес только подпискам в этих статусах (истекающая — активная); пусто или все — всем. Скрытый адрес по умолчанию тоже не выдаётся"`
	Trial       string   `json:"trial,omitempty" maxLength:"8" doc:"only — только пробным (пришли с пробного и ничего не оплатили сверх него), never — всем, кроме пробных; пусто — всем"`
	GroupMode   string   `json:"group_mode,omitempty" maxLength:"8" doc:"only — только клиентам групп groups, never — всем, кроме них; пусто — всем. Группа клиента — своя или его тарифа"`
	Groups      []int64  `json:"groups,omitempty" maxItems:"100" doc:"Группы для group_mode, по id; с режимом нужна хотя бы одна"`
	// SectionID is a pointer: a page that does not know the sections saves a host without one,
	// and the host stays in its section.
	SectionID *int64 `json:"section_id,omitempty" minimum:"0" doc:"Раздел, в котором сервер у клиентов: id раздела или 0, если без раздела. Не передан: раздел не меняется, у нового адреса раздела нет"`
}

func (b HostInput) host() domain.Host {
	return domain.Host{Address: b.Address, Port: b.Port, SNI: b.SNI, Host: b.Host,
		ALPN: b.ALPN, IPVersion: b.IPVersion, Mux: b.Mux.Enabled, MuxProtocol: b.Mux.Protocol, MuxPadding: b.Mux.Padding, CDN: b.CDN, Fragment: b.Fragment, Name: b.Name, Addresses: b.Addresses, SNIs: b.SNIs, States: b.States, Trial: b.Trial,
		GroupMode: b.GroupMode, Groups: b.Groups, Section: b.SectionID}
}

// int64sOrEmpty is list, an empty one for none: the API shows [] rather than null.
func int64sOrEmpty(list []int64) []int64 {
	if list == nil {
		return []int64{}
	}
	return list
}

type hostsOutput struct{ Body []HostView }
type hostOutput struct{ Body HostView }

type addHostInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body HostInput
}

type updateHostInput struct {
	ID     int64 `path:"id" minimum:"1"`
	HostID int64 `path:"host_id" minimum:"1"`
	Body   HostInput
}

type hostIDInput struct {
	ID     int64 `path:"id" minimum:"1"`
	HostID int64 `path:"host_id" minimum:"1"`
}

// strsOrEmpty is list, an empty one for none: the API shows [] rather than null.
func strsOrEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// viewHost is host r of an inbound whose own fingerprint is fp.
func viewHost(r db.InboundHost, fp string) HostView {
	alpn := r.Alpn
	if alpn == nil {
		alpn = []string{}
	}
	return HostView{Addresses: strsOrEmpty(r.Addresses), SNIs: strsOrEmpty(r.Snis), ID: r.ID, Default: r.Position == 0, Address: r.Address, Port: int(r.Port), SNI: r.Sni, Host: r.Host, Fingerprint: fp,
		ALPN: alpn, IPVersion: r.IpVersion, Mux: HostMux{Enabled: r.Mux, Protocol: r.MuxProtocol, Padding: r.MuxPadding}, CDN: r.Cdn, Fragment: r.Fragment, Name: r.Name, States: strsOrEmpty(r.States), Trial: r.Trial,
		GroupMode: r.GroupMode, Groups: int64sOrEmpty(r.Groups), SectionID: r.SectionID.Int64}
}

func (h *handlers) listInboundHosts(ctx context.Context, in *userIDInput) (*hostsOutput, error) {
	rows, err := h.d.Inbounds.Hosts(ctx, in.ID)
	if err != nil {
		return nil, hostError(err)
	}
	fp := h.inboundFingerprint(ctx, in.ID)
	out := &hostsOutput{Body: make([]HostView, 0, len(rows))}
	for _, r := range rows {
		out.Body = append(out.Body, viewHost(r, fp))
	}
	return out, nil
}

// inboundFingerprint is the fingerprint inbound id's template sets for its clients, "" for
// none (the panel's) or for a template that does not parse.
func (h *handlers) inboundFingerprint(ctx context.Context, id int64) string {
	in, err := h.d.Store.Q.GetInbound(ctx, id)
	if err != nil {
		return ""
	}
	t, err := proto.Parse(in.Config)
	if err != nil {
		return ""
	}
	return t.Ext().Client.Fingerprint
}

func (h *handlers) addInboundHost(ctx context.Context, in *addHostInput) (*hostOutput, error) {
	if err := requireSession(ctx, "address"); err != nil {
		return nil, err
	}
	if err := h.checkHostName(ctx, in.Body.Name); err != nil {
		return nil, err
	}
	row, err := h.d.Inbounds.AddHost(ctx, in.ID, in.Body.host())
	if err != nil {
		return nil, hostError(err)
	}
	// The node serves its certificate to the names of the inbound's addresses alone
	// (nodesync.serverNames): a new one reaches it before a client asks with it.
	h.d.Changes.SlotsChanged()
	h.auditHost(ctx, "inbound.host_add", in.ID, row)
	return &hostOutput{Body: viewHost(row, h.inboundFingerprint(ctx, in.ID))}, nil
}

func (h *handlers) updateInboundHost(ctx context.Context, in *updateHostInput) (*hostOutput, error) {
	if err := requireSession(ctx, "address"); err != nil {
		return nil, err
	}
	if err := h.checkHostName(ctx, in.Body.Name); err != nil {
		return nil, err
	}
	row, err := h.d.Inbounds.UpdateHost(ctx, in.ID, in.HostID, in.Body.host())
	if err != nil {
		return nil, hostError(err)
	}
	// The default host is the template's, and every address's name is one the node serves
	// its certificate to (nodesync.serverNames): clients get the change with their next update.
	h.d.Changes.SlotsChanged()
	h.auditHost(ctx, "inbound.host_update", in.ID, row)
	return &hostOutput{Body: viewHost(row, h.inboundFingerprint(ctx, in.ID))}, nil
}

// checkHostName holds a host's name to the rules of an inbound's: the variables are filled
// per user, and the build falls back to the inbound's name when what they fill to breaks them.
func (h *handlers) checkHostName(ctx context.Context, name string) error {
	if name = strings.TrimSpace(name); name == "" {
		return nil
	}
	if code := h.checkSubName(ctx, name); code != "" {
		return huma.Error422UnprocessableEntity("bad_name", &huma.ErrorDetail{Location: "body.name", Message: code})
	}
	return nil
}

func (h *handlers) deleteInboundHost(ctx context.Context, in *hostIDInput) (*struct{}, error) {
	if err := requireSession(ctx, "host_id"); err != nil {
		return nil, err
	}
	row, err := h.d.Inbounds.DeleteHost(ctx, in.ID, in.HostID)
	if err != nil {
		return nil, hostError(err)
	}
	h.d.Changes.SlotsChanged() // the node's TLS names (nodesync.serverNames)
	h.auditHost(ctx, "inbound.host_delete", in.ID, row)
	return nil, nil
}

func (h *handlers) auditHost(ctx context.Context, action string, inboundID int64, r db.InboundHost) {
	name := ""
	if in, err := h.d.Store.Q.GetInbound(ctx, inboundID); err == nil {
		name = in.Name
	}
	h.audit(ctx, sessionOf(ctx).AdminID, action, "inbound", name, map[string]any{"host_id": r.ID, "default": r.Position == 0,
		"address": r.Address, "port": r.Port, "sni": r.Sni, "host": r.Host,
		"alpn": r.Alpn, "ip_version": r.IpVersion, "mux": r.Mux, "mux_protocol": r.MuxProtocol, "mux_padding": r.MuxPadding, "cdn": r.Cdn, "fragment": r.Fragment,
		"group_mode": r.GroupMode, "groups": r.Groups, "section_id": r.SectionID.Int64})
}

// hostError maps the domain's refusals of a host to the API's codes: a field the inbound's
// template does not take is named as the host's field (body.sni).
func hostError(err error) error {
	var edit *domain.EditError
	switch {
	case errors.Is(err, domain.ErrUnknownInbound), errors.Is(err, domain.ErrUnknownHost):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, domain.ErrDefaultHost):
		return huma.Error409Conflict("default_host")
	case errors.As(err, &edit):
		return fieldErr("body."+edit.Field, edit.Err.Code)
	}
	// A group named that does not exist (domain.LockGroups).
	if fe, ok := fieldFromDomain(err); ok {
		return fe
	}
	return inboundError(err, false)
}
