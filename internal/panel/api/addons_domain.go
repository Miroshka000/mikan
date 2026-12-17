package api

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/settings"
)

// The addons' domain (addons v3, spec §8.6, §8.7): the name the addons' admin pages are to be
// served from, apart from the panel's own names, so that an addon's code never runs on the
// admin panel's origin. It has a certificate of its own (acme.AddonsDomain); while it has none
// trusted, the pages stay on the panel's own address. Until the panel serves the pages there,
// its requests get the plain 404 (app.subDomainRouter). It is saved as the panel keeps names
// (settings.FormerName): lower-case, without the final dot.

// mayGiveAddonsDomain refuses an addons' domain to a panel that does not run the addons of
// protocol v3 (Deps.AddonsV3): until they are released, nothing of theirs is set up there.
// Taking one off is never refused: one saved while they ran must not stay for good.
func (h *handlers) mayGiveAddonsDomain(b *patchSettingsBody) error {
	if b.AddonsDomain == nil || settings.FormerName(*b.AddonsDomain) == "" || h.d.AddonsV3 {
		return nil
	}
	return huma.Error409Conflict("addons_v3_off", &huma.ErrorDetail{Location: "body.addons_domain", Message: "addons_v3_off"})
}

// checkAddonsDomain says what is wrong with the addons' domain the request leaves (next; prev
// is the address saved): it is a name of its own, none of the panel's other names
// (addonsDomainClash), nor a former name, which the links handed out with it still lead to,
// and it leads to this server. Public DNS is asked only when the domain or the server's
// address changes.
func (h *handlers) checkAddonsDomain(ctx context.Context, prev, next settings.Address, b *patchSettingsBody) (*huma.ErrorDetail, error) {
	dom := next.AddonsDomain
	if dom == "" {
		return nil, nil
	}
	if d := addonsDomainClash(dom, next, b); d != nil {
		return d, nil
	}
	moved := !strings.EqualFold(dom, prev.AddonsDomain)
	if moved {
		former, err := h.formerOnceChanged(ctx, prev, next, dom)
		if err != nil {
			return nil, err
		}
		if former {
			return fieldDetail("body.addons_domain", "addons_domain_former", nil), nil
		}
	}
	if !moved && !addressMoved(prev, next) {
		return nil, nil
	}
	return h.domainHere(ctx, "body.addons_domain", dom, dnscheck.Own(next.PublicHost)), nil
}

// addonsDomainClash refuses the addons' domain dom when next has it as another name of the
// panel's: its domain, its address without one (a host name too), or the subscriptions'
// domain. Requests to the addons' domain reach the addons' pages alone, so the admin panel,
// its API or the links would be lost at it. The refusal is at the addons' domain when the
// request gives it, else at the field the request moved onto it.
func addonsDomainClash(dom string, next settings.Address, b *patchSettingsBody) *huma.ErrorDetail {
	var field, code string
	switch {
	case strings.EqualFold(dom, settings.FormerName(next.Domain)):
		field, code = "body.domain", "addons_domain_panel"
	case next.Domain == "" && strings.EqualFold(dom, settings.FormerName(next.PublicHost)):
		field, code = "body.public_host", "addons_domain_address"
	case strings.EqualFold(dom, settings.FormerName(next.SubDomain)):
		field, code = "body.sub_domain", "addons_domain_sub"
	default:
		return nil
	}
	if b.AddonsDomain != nil {
		return fieldDetail("body.addons_domain", code, nil)
	}
	return fieldDetail(field, "addons_domain_taken", nil)
}

// formerOnceChanged says whether name is a former name of the panel's once the address goes
// from prev to next: a saved one, or one this change leaves behind. The addons' domain of next
// is left out, or it would take the name off the list it is looked for in.
func (h *handlers) formerOnceChanged(ctx context.Context, prev, next settings.Address, name string) (bool, error) {
	list, err := h.d.Settings.Formers(ctx)
	if err != nil {
		return false, err
	}
	next.AddonsDomain = ""
	for _, f := range settings.NextFormers(list, prev, next, h.d.Now()) {
		if settings.FormerName(f.Name) == settings.FormerName(name) {
			return true, nil
		}
	}
	return false, nil
}
