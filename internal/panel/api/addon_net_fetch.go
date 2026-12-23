package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3secrets"
)

// A request the panel makes for an addon (spec §9.3): to a host of its egress, with the secrets it
// names in the places its manifest gives them. netfetch carries it out; here is who asks and by which
// manifest. The call has no idempotency key, so no transaction is around it, and none is opened here.

type addonFetchInput struct {
	AddonHintLang
	Item string `header:"Mikan-Item" doc:"id элемента configure: секреты и поля формы берутся те, что админ сейчас сохраняет"`
	Body struct {
		_          struct{}          `additionalProperties:"true"`
		Method     string            `json:"method" doc:"GET, HEAD, POST, PUT, PATCH или DELETE"`
		URL        string            `json:"url" doc:"Адрес, только https. У секрета с inject url адрес даёт секрет, а здесь пусто или ?параметры"`
		Headers    map[string]string `json:"headers,omitempty"`
		Body       string            `json:"body,omitempty" doc:"Тело текстом"`
		BodyBase64 []byte            `json:"body_base64,omitempty" doc:"Тело байтами, вместо body"`
		Secrets    []string          `json:"secrets,omitempty" doc:"Имена секретов из манифеста, до 4"`
		TimeoutMS  int64             `json:"timeout_ms,omitempty" doc:"Сколько ждать хост, от 1 до 30000 мс; без поля 10000"`
	}
}

// AddonFetchAnswer is the host's answer without the secrets that went to it: netfetch.Answer.
type AddonFetchAnswer struct {
	Status     int                 `json:"status" doc:"Статус ответа хоста"`
	Headers    map[string][]string `json:"headers"`
	Body       *string             `json:"body,omitempty" doc:"Тело, если оно в UTF-8"`
	BodyBase64 []byte              `json:"body_base64,omitempty" doc:"Любое другое тело"`
}

type addonFetchOutput struct{ Body AddonFetchAnswer }

func (h *handlers) registerAddonNetFetch() {
	huma.Register(h.api, huma.Operation{OperationID: "fetch-addon-net", Method: http.MethodPost, Path: "/api/v1/addon/net/fetch",
		Summary: "Запрос к хосту с секретами аддона",
		Description: "Только на слушателе аддонов. Хост — из egress манифеста, секреты панель ставит на места из `inject`. Любой ответ хоста — 200 с его статусом внутри, " +
			"редиректы не исполняются, значения секретов вымараны. Тело ответа — до 1 МиБ после распаковки.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, Metadata: secretBody}, h.fetchAddonNet)
	h.registerAddonSecrets()
}

func (h *handlers) fetchAddonNet(ctx context.Context, in *addonFetchInput) (*addonFetchOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	b := &in.Body
	answer, err := h.d.AddonGate.NetFetch.Fetch(ctx, p.IID, &netfetch.Request{Method: b.Method, URL: b.URL, Headers: b.Headers,
		Body: b.Body, BodyBase64: b.BodyBase64, Secrets: b.Secrets, TimeoutMS: b.TimeoutMS}, h.d.AddonGate.Secrets.Of(secretUser(p, in.Item)))
	if err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	return &addonFetchOutput{Body: AddonFetchAnswer(*answer)}, nil
}

// secretUser is the installation p as it uses its secrets for the item of the inbox a request names.
func secretUser(p v3auth.Principal, item string) v3secrets.User {
	return v3secrets.User{IID: p.IID, ManifestSHA256: p.ManifestSHA256, Item: strings.TrimSpace(item), PaymentProvider: p.PaymentProvider}
}

// secretRefusal is err of net/fetch or of a use of a secret as the API answers it.
func secretRefusal(err error, lang spec.Lang) error {
	var refused *netfetch.Error
	var field *netfetch.FieldError
	switch {
	case errors.As(err, &refused):
		p := v3auth.NewProblem(refused.Code, lang).WithValue(refused.Value)
		if refused.Secret != "" {
			p.Errors[0].Message = refused.Secret
		}
		if refused.Wait > 0 {
			return huma.ErrorWithHeaders(p, http.Header{"Retry-After": {retryAfter(refused.Wait)}})
		}
		return p
	case errors.As(err, &field):
		return fieldErr("body."+field.Field, field.Code)
	case errors.Is(err, v3auth.ErrNotFound): // removed since the token was read: the next request says so too
		return v3auth.NewProblem(addonauth.CodeUnauthorized, lang)
	}
	return err
}
