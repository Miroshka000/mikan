package api

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/frontpage"
	"mikan/internal/hostname"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/subsrc"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/serve"
	"mikan/internal/sub/xray"
	"mikan/internal/textutil"
)

// What PATCH /settings checks before it saves anything: who may set what, the form of the
// values, what they mean for the subscriptions, and that the names lead to this server.

// mayPatchSettings refuses what the caller may not set: the admin's own page before there
// is one, and the fields only a session changes to a key.
func mayPatchSettings(ctx context.Context, b *patchSettingsBody) error {
	// The admin's own page can be chosen once there is one.
	if t := b.SiteTemplate; t != nil && *t == frontpage.Custom && frontpage.Page(frontpage.Custom) == nil {
		return fieldErr("body.site_template", "bad_front_page")
	}
	for _, f := range settingFields {
		if f.session && f.given(b) {
			if err := requireSession(ctx, f.name); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkSettings checks the body's values: their form, what they mean for the subscriptions,
// then, if all that passed, the names in public DNS. The details are the fields refused.
func (h *handlers) checkSettings(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	details, err := h.checkSettingsForm(ctx, b)
	if err != nil {
		return nil, err
	}
	texts, err := h.checkSettingsTexts(ctx, b)
	if err != nil {
		return nil, err
	}
	details = append(details, texts...)
	sub, err := h.checkSettingsSub(ctx, b)
	if err != nil {
		return nil, err
	}
	return h.checkSettingsNames(ctx, b, append(details, sub...))
}

// checkSettingsForm checks the access to payments, the addresses and the devices' rules.
func (h *handlers) checkSettingsForm(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	details, err := h.checkPaymentAccess(ctx, b.PaymentAccess)
	if err != nil {
		return nil, err
	}
	if b.PublicHost != nil && !hostname.Valid(*b.PublicHost) {
		details = append(details, fieldDetail("body.public_host", "public_host_invalid", nil))
	}
	if b.DeviceUnbind != nil {
		var fe *domain.FieldError
		if err := b.DeviceUnbind.Validate(); errors.As(err, &fe) {
			details = append(details, fieldDetail("body.device_unbind."+fe.Field, fe.Code, nil))
		}
	}
	if b.LinkReissue != nil {
		var fe *domain.FieldError
		if err := b.LinkReissue.Validate(); errors.As(err, &fe) {
			details = append(details, fieldDetail("body.link_reissue."+fe.Field, fe.Code, nil))
		}
	}
	if b.Domain != nil && *b.Domain != "" && !hostname.Valid(*b.Domain) {
		details = append(details, fieldDetail("body.domain", "domain_invalid", nil))
	}
	// The subscription domain is a name of its own: a CA certifies it apart from the panel's.
	if b.SubDomain != nil {
		if d := strings.TrimSpace(*b.SubDomain); d != "" && (!hostname.Name(d) || hostname.Reserved(d)) {
			details = append(details, fieldDetail("body.sub_domain", "sub_domain_invalid", nil))
		}
	}
	return details, nil
}

// checkPaymentAccess checks the access to payments the body sets, cfg (nil when it sets
// none): its limits and domains, which Validate puts in the form they are saved in, then
// whether its inbound may serve it (PaymentAccess.Matches).
func (h *handlers) checkPaymentAccess(ctx context.Context, cfg *domain.PaymentAccess) ([]error, error) {
	if cfg == nil {
		return nil, nil
	}
	var details []error
	if err := cfg.Validate(); err != nil {
		details = append(details, fieldDetail("body.sub_payment_access", err.Error(), nil))
	} else if cfg.InboundID != 0 {
		in, err := h.d.Store.Q.GetInbound(ctx, cfg.InboundID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if !cfg.Matches(in) {
			details = append(details, fieldDetail("body.sub_payment_access.inbound_id", "payment_access_inbound", nil))
		}
	}
	return details, nil
}

// checkSettingsTexts checks the links, the texts and the colors the apps and the pages show,
// and Happ's own settings.
func (h *handlers) checkSettingsTexts(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	var details []error
	if b.SupportURL != nil && strings.TrimSpace(*b.SupportURL) != "" && !textutil.ValidLink(strings.TrimSpace(*b.SupportURL), serve.AppLinks) {
		details = append(details, fieldDetail("body.support_url", "support_url_invalid", nil))
	}
	if b.AnnounceURL != nil && *b.AnnounceURL != "" && !textutil.ValidLink(strings.TrimSpace(*b.AnnounceURL), serve.AppLinks) {
		details = append(details, fieldDetail("body.sub_announce_url", "support_url_invalid", nil))
	}
	// A {word} that is no variable stays as text: an old announcement may hold one.
	if b.SubTitle != nil && strings.ContainsAny(*b.SubTitle, "\r\n") {
		details = append(details, fieldDetail("body.sub_title", "one_line", nil))
	}
	// The announcement keeps its lines on the page and in the Mini App, a few of them.
	if b.Announce != nil && strings.Count(*b.Announce, "\n") >= serve.AnnounceLines {
		details = append(details, fieldDetail("body.sub_announce", "announce_lines", nil))
	}
	if b.BrandAccent != nil && *b.BrandAccent != "" && !serve.ValidAccent(strings.TrimSpace(*b.BrandAccent)) {
		details = append(details, fieldDetail("body.brand_accent", "color_invalid", nil))
	}
	if b.BrandLogoURL != nil && *b.BrandLogoURL != "" && !textutil.ValidLink(strings.TrimSpace(*b.BrandLogoURL), serve.LogoLinks) {
		details = append(details, fieldDetail("body.brand_logo_url", "url_invalid", nil))
	}
	return h.checkHapp(ctx, b, details)
}

// checkHapp checks Happ's own settings and adds what it refuses to details: the routing, the
// provider id, and that hiding the servers' settings in Happ comes with a provider id, the
// body's or the saved one, since Happ ignores the header without one.
func (h *handlers) checkHapp(ctx context.Context, b *patchSettingsBody, details []error) ([]error, error) {
	if b.HappRouting != nil && strings.TrimSpace(*b.HappRouting) != "" && !xray.ValidHappRouting(strings.TrimSpace(*b.HappRouting)) {
		details = append(details, fieldDetail("body.happ_routing", "happ_routing", nil))
	}
	if b.HappProvider != nil && strings.TrimSpace(*b.HappProvider) != "" && !serve.ValidHappProviderID(strings.TrimSpace(*b.HappProvider)) {
		details = append(details, fieldDetail("body.happ_provider_id", "happ_provider_id", nil))
	}
	if b.HappHide == nil || !*b.HappHide {
		return details, nil
	}
	provider, _, err := settings.Get[string](ctx, h.d.Settings, settings.KeyHappProvider)
	if err != nil {
		return nil, err
	}
	if b.HappProvider != nil {
		provider = strings.TrimSpace(*b.HappProvider)
	}
	if provider == "" {
		details = append(details, fieldDetail("body.happ_hide_settings", "happ_needs_provider", nil))
	}
	return details, nil
}

// checkSettingsSub checks what the subscriptions are made of: the groups, the rules and the
// routes, the subscriptions' port, and the certificate authority.
func (h *handlers) checkSettingsSub(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	// What the rules' and the routes' targets of a node or an inbound are checked by, read once.
	var have func(routing.Target) bool
	if b.SubRules != nil || b.SubRoutes != nil {
		var err error
		if have, err = h.targetsHave(ctx); err != nil {
			return nil, err
		}
	}
	details, err := h.checkGroupsAndRules(ctx, b, have)
	if err != nil {
		return nil, err
	}
	if b.SubPort != nil {
		if d, err := h.checkSubPort(ctx, *b.SubPort); err != nil {
			return nil, err
		} else if d != nil {
			details = append(details, d)
		}
	}
	if b.SubRoutes != nil {
		if err := b.SubRoutes.Check(have); err != nil {
			details = append(details, fieldDetail("body.sub_routes", err.Error(), nil))
		}
	}
	if b.ACMECA != nil || b.ACMEEmail != nil || b.ACMEEABKID != nil || b.ACMEEABHMAC != nil {
		ds, err := h.checkCA(ctx, b.ACMECA, b.ACMEEmail, b.ACMEEABKID, b.ACMEEABHMAC)
		if err != nil {
			return nil, err
		}
		details = append(details, ds...)
	}
	return details, nil
}

// checkGroupsAndRules checks new group names, the rules of the templates that name them, and
// the rules against the groups they will meet.
func (h *handlers) checkGroupsAndRules(ctx context.Context, b *patchSettingsBody, have func(routing.Target) bool) ([]error, error) {
	if b.SubGroupMain == nil && b.SubGroupAuto == nil && b.SubRules == nil {
		return nil, nil
	}
	cur, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	next := cur
	if b.SubGroupMain != nil {
		next.Main = strings.TrimSpace(*b.SubGroupMain)
	}
	if b.SubGroupAuto != nil {
		next.Auto = strings.TrimSpace(*b.SubGroupAuto)
	}
	var details []error
	if b.SubGroupMain != nil || b.SubGroupAuto != nil {
		details = append(details, h.checkGroups(ctx, next)...)
		d, err := h.groupInTemplateRules(ctx, cur, next, b.SubGroupMain != nil)
		if err != nil {
			return nil, err
		}
		if d != nil {
			details = append(details, d)
		}
	}
	d, err := h.checkRules(ctx, b, next, have)
	if err != nil {
		return nil, err
	}
	if d != nil {
		details = append(details, d)
	}
	return details, nil
}

// checkSettingsNames checks that the domains lead to this server, once the cheap checks
// passed (no details yet): it asks public DNS.
func (h *handlers) checkSettingsNames(ctx context.Context, b *patchSettingsBody, details []error) ([]error, error) {
	// The domain must lead to this server: checked when it or the server's address changes.
	if (b.Domain != nil || b.PublicHost != nil) && len(details) == 0 {
		d, err := h.checkDomainHere(ctx, b)
		if err != nil {
			return nil, err
		}
		if d != nil {
			details = append(details, d)
		}
	}
	if (b.SubDomain != nil || b.SubExternal != nil || b.PublicHost != nil || b.Domain != nil) && len(details) == 0 {
		ds, err := h.checkSubDomain(ctx, b)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			details = append(details, d)
		}
	}
	return details, nil
}

// checkDomainHere checks the panel's domain, new or on a new address of the server, leads to
// the server.
func (h *handlers) checkDomainHere(ctx context.Context, b *patchSettingsBody) (*huma.ErrorDetail, error) {
	cur, err := h.d.Settings.String(ctx, settings.KeyDomain)
	if err != nil {
		return nil, err
	}
	dom := cur
	if b.Domain != nil {
		dom = strings.TrimSpace(*b.Domain)
	}
	if dom == "" || (dom == cur && b.PublicHost == nil) {
		return nil, nil
	}
	var host string
	if b.PublicHost != nil {
		host = strings.TrimSpace(*b.PublicHost)
	} else if host, err = h.d.Settings.String(ctx, settings.KeyPublicHost); err != nil {
		return nil, err
	}
	return h.domainHere(ctx, "body.domain", dom, dnscheck.Own(host)), nil
}

// checkRules checks the rules against the groups next they will meet: the body's rules, their
// targets of a node or an inbound by have too (targetsHave), or the saved ones when only a
// group is renamed, which must not leave a rule pointing nowhere (group_in_rules). nil when
// they read.
func (h *handlers) checkRules(ctx context.Context, b *patchSettingsBody, next submodel.GroupNames, have func(routing.Target) bool) (*huma.ErrorDetail, error) {
	var err error
	if b.SubRules != nil {
		_, err = routing.CheckRules(*b.SubRules, next, have)
	} else {
		saved, serr := h.d.Settings.String(ctx, settings.KeyRules)
		if serr != nil {
			return nil, serr
		}
		_, err = routing.ParseRules(saved, next)
	}
	var re *routing.RuleError
	if err == nil || !errors.As(err, &re) {
		return nil, err
	}
	field := "body.sub_rules"
	if b.SubRules == nil {
		field, re.Code = "body.sub_group_main", "group_in_rules"
		if b.SubGroupMain == nil {
			field = "body.sub_group_auto"
		}
	}
	return fieldDetail(field, re.Code, re.Line), nil
}

// subPortReserved can never serve subscriptions: SSH, and 80 that Let's Encrypt needs.
var subPortReserved = map[int]bool{22: true, 80: true}

// checkSubPort says what is wrong with port as the subscription port, or nil: it has to
// differ from the panel's port and stay clear of what the panel's own node listens on
// over TCP (an inbound or the cascade relay), which shares the panel's server.
func (h *handlers) checkSubPort(ctx context.Context, port int) (*huma.ErrorDetail, error) {
	if port == 0 {
		return nil, nil
	}
	if subPortReserved[port] {
		return fieldDetail("body.sub_port", "sub_port_reserved", port), nil
	}
	panelPort, _, err := settings.Get[int](ctx, h.d.Settings, settings.KeyPanelPort)
	if err != nil {
		return nil, err
	}
	if port == panelPort {
		return subPortTaken(domain.PortHolder{Kind: domain.PortPanel}, port), nil
	}
	// Only the panel's own node shares its server, and a panel installed alone runs none.
	if h.d.LocalNodeOff {
		return nil, nil
	}
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n.Address != "" {
			continue
		}
		ports, err := domain.NodePorts(ctx, h.d.Store.Q, n)
		if err != nil {
			return nil, err
		}
		if owner, busy := ports.Busy(strconv.Itoa(port), "tcp", domain.PortHolder{Kind: domain.PortSub}); busy {
			return subPortTaken(owner, port), nil
		}
	}
	return nil, nil
}

// subPortTaken is the refusal of port for the subscription, held by owner: an inbound is
// named, anything else goes with the port.
func subPortTaken(owner domain.PortHolder, port int) *huma.ErrorDetail {
	var value any = port
	if owner.Kind == domain.PortInbound {
		value = owner.Name
	}
	return fieldDetail("body.sub_port", owner.SubCode(), value)
}

// checkGroups: a profile with a group named like a proxy, a built-in policy or the
// other group does not load in any Clash app.
func (h *handlers) checkGroups(ctx context.Context, g submodel.GroupNames) []error {
	var out []error
	if err := submodel.ValidName(g.Main); err != nil {
		out = append(out, fieldDetail("body.sub_group_main", err.Error(), nil))
	}
	if err := submodel.ValidName(g.Auto); err != nil {
		out = append(out, fieldDetail("body.sub_group_auto", err.Error(), nil))
	}
	if strings.EqualFold(g.Auto, submodel.AliasGroup) {
		out = append(out, fieldDetail("body.sub_group_auto", "group_alias_taken", submodel.AliasGroup))
	}
	if strings.EqualFold(g.Main, g.Auto) {
		out = append(out, fieldDetail("body.sub_group_auto", "groups_same", nil))
	}
	if inbounds, err := h.d.Store.Q.ListInbounds(ctx); err == nil {
		for _, in := range inbounds {
			name := domain.ProxyName(in)
			if strings.EqualFold(name, g.Main) {
				out = append(out, fieldDetail("body.sub_group_main", "group_is_proxy", in.Name))
			}
			if strings.EqualFold(name, g.Auto) {
				out = append(out, fieldDetail("body.sub_group_auto", "group_is_proxy", in.Name))
			}
		}
	}
	return out
}

// checkSubName validates an inbound's name in the subscription and returns an error
// code, "" when the name is fine.
func (h *handlers) checkSubName(ctx context.Context, name string) string {
	if err := submodel.ValidName(name); err != nil {
		return err.Error()
	}
	g, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return ""
	}
	if err := g.CheckName(name); err != nil {
		return err.Error()
	}
	return ""
}

// checkCA: ZeroSSL needs an e-mail, Google an EAB key; what is given is checked for form.
// What the request leaves out is the saved value.
func (h *handlers) checkCA(ctx context.Context, ca, email, kid, hmac *string) ([]error, error) {
	cur := func(v *string, key string) (string, error) {
		if v != nil {
			return strings.TrimSpace(*v), nil
		}
		return h.d.Settings.String(ctx, key)
	}
	chosen, err := acme.ChosenCA(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	if ca != nil {
		chosen = *ca
	}
	e, err := cur(email, settings.KeyACMEEmail)
	if err != nil {
		return nil, err
	}
	k, err := cur(kid, settings.KeyACMEEABKID)
	if err != nil {
		return nil, err
	}
	m, err := cur(hmac, settings.KeyACMEEABHMAC)
	if err != nil {
		return nil, err
	}
	var out []error
	if e != "" && !acme.ValidEmail(e) {
		out = append(out, fieldDetail("body.acme_email", "email_invalid", nil))
	}
	if k != "" && !acme.ValidEABKID(k) {
		out = append(out, fieldDetail("body.acme_eab_kid", "eab_kid_invalid", nil))
	}
	if m != "" && !acme.ValidEABKey(m) {
		out = append(out, fieldDetail("body.acme_eab_hmac", "eab_hmac_invalid", nil))
	}
	switch chosen {
	case acme.CAZeroSSL:
		if e == "" {
			out = append(out, fieldDetail("body.acme_email", "zerossl_email_required", nil))
		}
	case acme.CAGoogle:
		if k == "" {
			out = append(out, fieldDetail("body.acme_eab_kid", "google_eab_required", nil))
		}
		if m == "" {
			out = append(out, fieldDetail("body.acme_eab_hmac", "google_eab_required", nil))
		}
	}
	return out, nil
}

// stageNewNames gets the certificates of the names a change of the address brings ready
// before it is saved: the panel's new name (its domain, or its address without one) and the
// new subscription domain. A name that cannot have one yet is a field's error, with the
// code of the CA's refusal as its value; cert_ordering when the order is still running.
func (h *handlers) stageNewNames(ctx context.Context, prev settings.Address, b *patchSettingsBody) []error {
	next := prev
	if b.Domain != nil {
		next.Domain = strings.TrimSpace(*b.Domain)
	}
	if b.PublicHost != nil {
		next.PublicHost = strings.TrimSpace(*b.PublicHost)
	}
	if b.SubExternal != nil {
		next.SubExternal = *b.SubExternal
	}
	if b.SubDomain != nil {
		next.SubDomain = strings.TrimSpace(*b.SubDomain)
	}
	var out []error
	field := "body.domain"
	if b.Domain == nil {
		field = "body.public_host"
	}
	if h.d.StageCert != nil && next.Identifier() != "" && !strings.EqualFold(prev.Identifier(), next.Identifier()) {
		if d := stagedDetail(field, h.d.StageCert(ctx, next.Identifier(), renewWait)); d != nil {
			out = append(out, d)
		}
	}
	if h.d.StageSubCert != nil && !next.SubExternal && next.SubDomain != "" && (prev.SubExternal || !strings.EqualFold(prev.SubDomain, next.SubDomain)) {
		if d := stagedDetail("body.sub_domain", h.d.StageSubCert(ctx, next.SubDomain, renewWait)); d != nil {
			out = append(out, d)
		}
	}
	return out
}

func stagedDetail(field string, s acme.Staged) *huma.ErrorDetail {
	switch {
	case s.OK:
		return nil
	case s.Ordering:
		return fieldDetail(field, "cert_ordering", nil)
	}
	return fieldDetail(field, "cert_not_ready", s.Code)
}
