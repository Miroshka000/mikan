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

// checkAddonsDomain says what is wrong with the addons' domain the request leaves (next; prev
// is the address saved): it is a name of its own, neither the panel's domain nor the
// subscriptions' (addonsDomainClash), nor a former name, which the links handed out with it
// still lead to, and it leads to this server. Public DNS is asked only when the domain or the
// server's address changes.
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
	if !moved && b.PublicHost == nil {
		return nil, nil
	}
	return h.domainHere(ctx, "body.addons_domain", dom, dnscheck.Own(next.PublicHost)), nil
}

// addonsDomainClash refuses the addons' domain dom when next has it as the panel's domain or
// the subscriptions': its requests would reach the addons' pages alone. The refusal is at the
// addons' domain when the request gives it, else at the field the request moved onto it.
func addonsDomainClash(dom string, next settings.Address, b *patchSettingsBody) *huma.ErrorDetail {
	var field, code string
	switch {
	case strings.EqualFold(dom, next.Domain):
		field, code = "body.domain", "addons_domain_panel"
	case strings.EqualFold(dom, next.SubDomain):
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
