package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/proto"
)

// Where the panel's TLS fingerprints are outdated, and one button that replaces them all
// (Settings → Subscription): the panel's own, the protocols' own and the external proxies'
// of the servers' routing (domain.OutdatedFingerprints). Nothing changes by itself.

// FingerprintsView is every place an outdated fingerprint is set.
type FingerprintsView struct {
	Default         string                    `json:"default" doc:"Общий отпечаток (client_fingerprint): его получают подключения без своего"`
	DefaultOutdated bool                      `json:"default_outdated" doc:"Общий отпечаток устарел: замена поставит вместо него replacement"`
	Replacement     string                    `json:"replacement" doc:"Что замена ставит внешним прокси и общему отпечатку, если он устарел: общий, если он из рекомендуемых (chrome, firefox, safari, random), иначе chrome"`
	Inbounds        []domain.OutdatedInbound  `json:"inbounds" doc:"Подключения со своим устаревшим отпечатком: замена убирает его, и они получают общий"`
	Outbounds       []domain.OutdatedOutbound `json:"outbounds" doc:"Внешние прокси маршрутизации серверов (VLESS) с устаревшим отпечатком: замена ставит им replacement"`
}

// FingerprintsReplaced is what a replacement did: the places it changed and those it could
// not, each with the refusal its own form gives, and what is left outdated.
type FingerprintsReplaced struct {
	Replaced int                  `json:"replaced" doc:"Сколько мест заменено, общий отпечаток тоже"`
	Failed   []FingerprintFailure `json:"failed" doc:"Что заменить не вышло, с причиной; остальное заменено"`
	Left     FingerprintsView     `json:"left" doc:"Что осталось устаревшим после замены"`
}

// FingerprintFailure is a place the replacement could not change.
type FingerprintFailure struct {
	Kind string `json:"kind" enum:"inbound,outbound"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Code string `json:"code" doc:"Причина, как у формы подключения или внешнего прокси (например, нода не ответила на проверку)"`
}

type fingerprintsOutput struct{ Body FingerprintsView }
type fingerprintsReplacedOutput struct{ Body FingerprintsReplaced }

func (h *handlers) registerFingerprints() {
	huma.Register(h.api, huma.Operation{OperationID: "get-outdated-fingerprints", Method: http.MethodGet, Path: "/api/v1/settings/fingerprints",
		Summary: "Где задан устаревший отпечаток TLS: общий, у подключений, у внешних прокси", Tags: []string{"settings"}}, h.outdatedFingerprints)
	huma.Register(h.api, huma.Operation{OperationID: "replace-outdated-fingerprints", Method: http.MethodPost, Path: "/api/v1/settings/fingerprints/replace",
		Summary: "Заменить все устаревшие отпечатки: у подключений — на общий, у внешних прокси и общего — на replacement",
		Tags:    []string{"settings"}, Metadata: sessionOnly, Extensions: sessionOnlyExt}, h.replaceOutdatedFingerprints)
}

func (h *handlers) outdatedFingerprints(ctx context.Context, _ *struct{}) (*fingerprintsOutput, error) {
	v, err := h.fingerprintsView(ctx)
	if err != nil {
		return nil, err
	}
	return &fingerprintsOutput{Body: v}, nil
}

// fingerprintsView reads the panel's fingerprint as subscriptions read it: one of the wrong
// shape is the default one (settings_read).
func (h *handlers) fingerprintsView(ctx context.Context) (FingerprintsView, error) {
	shared, _, err := settings.Get[string](ctx, h.d.Settings, settings.KeyFingerprint)
	if err != nil {
		return FingerprintsView{}, err
	}
	if !proto.ValidFingerprint(shared) {
		shared = proto.DefaultFingerprint
	}
	ins, err := h.d.Inbounds.OutdatedFingerprints(ctx)
	if err != nil {
		return FingerprintsView{}, err
	}
	outs, err := h.d.Routing.OutdatedFingerprints(ctx)
	if err != nil {
		return FingerprintsView{}, err
	}
	return FingerprintsView{Default: shared, DefaultOutdated: proto.OutdatedFingerprint(shared), Replacement: domain.FingerprintFor(shared),
		Inbounds: ins, Outbounds: outs}, nil
}

// replaceOutdatedFingerprints puts a recommended fingerprint wherever an outdated one is: the
// panel's own first, as the protocols then follow it, each protocol through its own form's
// check, each external proxy as its fingerprint alone. A place that refuses stays as it was
// and is named; the others are changed all the same. One line of the journal says it all.
func (h *handlers) replaceOutdatedFingerprints(ctx context.Context, _ *struct{}) (*fingerprintsReplacedOutput, error) {
	if err := requireSession(ctx, ""); err != nil {
		return nil, err
	}
	before, err := h.fingerprintsView(ctx)
	if err != nil {
		return nil, err
	}
	to := before.Replacement
	out := FingerprintsReplaced{Failed: []FingerprintFailure{}}
	details := map[string]any{}
	if before.DefaultOutdated {
		if err := settings.Set(ctx, h.d.Settings, settings.KeyFingerprint, to); err != nil {
			return nil, err
		}
		out.Replaced++
		details["default"] = map[string]string{"from": before.Default, "to": to}
	}
	none := ""
	var inbounds, outbounds []map[string]any
	for _, in := range before.Inbounds {
		if _, _, err := h.d.Inbounds.Update(ctx, in.ID, domain.InboundPatch{Fingerprint: &none}); err != nil {
			out.Failed = append(out.Failed, FingerprintFailure{Kind: "inbound", ID: in.ID, Name: in.Name, Code: h.refusalCode(ctx, inboundError(err, false))})
			continue
		}
		out.Replaced++
		inbounds = append(inbounds, map[string]any{"id": in.ID, "name": in.Name, "from": in.Fingerprint})
	}
	for _, o := range before.Outbounds {
		if _, err := h.d.Routing.SetOutboundFingerprint(ctx, o.ID, to); err != nil {
			out.Failed = append(out.Failed, FingerprintFailure{Kind: "outbound", ID: o.ID, Name: o.Name, Code: h.refusalCode(ctx, routingError(err))})
			continue
		}
		out.Replaced++
		outbounds = append(outbounds, map[string]any{"id": o.ID, "name": o.Name, "from": o.Fingerprint, "to": to})
	}
	if inbounds != nil {
		details["inbounds"] = inbounds
	}
	if outbounds != nil {
		details["outbounds"] = outbounds
	}
	if out.Replaced > 0 {
		// The subscriptions (the panel's own and the protocols') and the nodes (the external
		// proxies) take the change with the next sync.
		h.d.Changes.SlotsChanged()
		h.audit(ctx, sessionOf(ctx).AdminID, "settings.fingerprints_replaced", "", "", details)
	}
	if out.Left, err = h.fingerprintsView(ctx); err != nil {
		return nil, err
	}
	return &fingerprintsReplacedOutput{Body: out}, nil
}

// refusalCode is the code of the API's refusal err: its field's, else its own. Any other error
// is logged and named internal.
func (h *handlers) refusalCode(ctx context.Context, err error) string {
	var em *huma.ErrorModel
	if errors.As(err, &em) {
		if len(em.Errors) > 0 && em.Errors[0].Message != "" {
			return em.Errors[0].Message
		}
		if em.Detail != "" {
			return em.Detail
		}
		if em.Title != "" {
			return em.Title
		}
		return strconv.Itoa(em.Status)
	}
	h.d.Log.WarnContext(ctx, "fingerprint not replaced", "err", err)
	return "internal"
}
