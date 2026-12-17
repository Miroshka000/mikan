package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/settings"
)

// The subscription domain: links on a name of their own, apart from the panel's, with a
// certificate of their own (acme.SubDomain). Requests to it reach the subscriptions alone.

// SubCerts is the subscription domain's certificate (acme.Manager).
type SubCerts interface {
	Status() acme.Status
	RenewNow(ctx context.Context, wait time.Duration) (acme.Status, bool)
	SetCustom(ctx context.Context, certPEM, keyPEM []byte) error
	ClearCustom() error
}

func (h *handlers) registerSubDomain() {
	tags := []string{"settings"}
	huma.Register(h.api, huma.Operation{OperationID: "renew-sub-certificate", Method: http.MethodPost, Path: "/api/v1/settings/sub-certificate/renew",
		Summary: "Получить сертификат домена подписки сейчас: ждёт до 90 с и отвечает тем, что вышло", Tags: tags}, h.renewSubCertificate)
	huma.Register(h.api, huma.Operation{OperationID: "set-sub-certificate", Method: http.MethodPut, Path: "/api/v1/settings/sub-certificate",
		Summary: "Поставить свой сертификат домену подписки", Tags: tags, Metadata: sessionOnly, Extensions: sessionOnlyExt}, h.setSubCertificate)
	huma.Register(h.api, huma.Operation{OperationID: "clear-sub-certificate", Method: http.MethodDelete, Path: "/api/v1/settings/sub-certificate",
		Summary: "Убрать свой сертификат домена подписки: вернётся автоматический", Tags: tags, Metadata: sessionOnly, Extensions: sessionOnlyExt,
		DefaultStatus: http.StatusNoContent}, h.clearSubCertificate)
}

// checkSubDomain says what is wrong with the subscription domain the request leaves (next;
// prev is the address saved): it is not the panel's own name, and it leads to this server.
// Checked when it, the panel's domain or the server's address is given; public DNS only when
// it changes, comes back from an external mikan-sub, or the server's address moves.
func (h *handlers) checkSubDomain(ctx context.Context, prev, next settings.Address, b *patchSettingsBody) *huma.ErrorDetail {
	dom := next.SubDomain
	if dom == "" {
		if next.SubExternal {
			return fieldDetail("body.sub_domain", "sub_domain_required", nil)
		}
		return nil
	}
	if d := subDomainClash(dom, next, b); d != nil {
		return d
	}
	if next.SubExternal || strings.EqualFold(dom, prev.SubDomain) && !prev.SubExternal && !addressMoved(prev, next) {
		return nil
	}
	return h.domainHere(ctx, "body.sub_domain", dom, dnscheck.Own(next.PublicHost))
}

// subDomainClash refuses the subscriptions' domain dom when next has it as the panel's own
// name: its domain, or without one its address, which may be a host name. The refusal is at
// the subscriptions' domain when the request gives it, else at the field the request moved
// onto it.
func subDomainClash(dom string, next settings.Address, b *patchSettingsBody) *huma.ErrorDetail {
	name := settings.FormerName(dom)
	var field string
	switch {
	case name == settings.FormerName(next.Domain):
		field = "body.domain"
	case next.Domain == "" && name == settings.FormerName(next.PublicHost):
		field = "body.public_host"
	default:
		return nil
	}
	if b.SubDomain != nil {
		return fieldDetail("body.sub_domain", "sub_domain_panel", nil)
	}
	return fieldDetail(field, "sub_domain_taken", nil)
}

func (h *handlers) renewSubCertificate(ctx context.Context, _ *struct{}) (*certificateOutput, error) {
	if h.d.SubCerts == nil {
		return nil, huma.Error409Conflict("acme_disabled")
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.renew_sub_certificate", "", "", nil)
	st, _ := h.d.SubCerts.RenewNow(ctx, renewWait)
	return &certificateOutput{Body: st}, nil
}

func (h *handlers) setSubCertificate(ctx context.Context, in *certInput) (*settingsOutput, error) {
	if h.d.SubCerts == nil {
		return nil, huma.Error409Conflict("acme_disabled")
	}
	dom, err := h.d.Settings.String(ctx, settings.KeySubDomain)
	if err != nil {
		return nil, err
	}
	if dom == "" {
		return nil, huma.Error409Conflict("sub_domain_unset")
	}
	if err := h.d.SubCerts.SetCustom(ctx, []byte(in.Body.Cert), []byte(in.Body.Key)); err != nil {
		return nil, certError(err, dom)
	}
	st := h.d.SubCerts.Status()
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.sub_certificate", "", "", map[string]any{"kind": "custom", "names": st.Names, "not_after": st.NotAfter})
	v, err := h.readSettings(ctx)
	if err != nil {
		return nil, err
	}
	return &settingsOutput{Body: v}, nil
}

func (h *handlers) clearSubCertificate(ctx context.Context, _ *struct{}) (*struct{}, error) {
	if h.d.SubCerts == nil {
		return nil, huma.Error409Conflict("acme_disabled")
	}
	if err := h.d.SubCerts.ClearCustom(); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.sub_certificate", "", "", map[string]any{"kind": "automatic"})
	return nil, nil
}
