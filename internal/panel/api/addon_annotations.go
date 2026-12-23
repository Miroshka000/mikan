package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// The addon's own annotations of subscriptions by its scope users:annotate (spec §4.3,
// addon_api.yaml). Whose they are the token says, never the request (И9).

const annotationsPath = "/api/v1/users/{id}/annotations"

// AddonAnnotations is what an addon put on a subscription.
type AddonAnnotations struct {
	Annotations map[string]string `json:"annotations" doc:"Свои пометки аддона: ключ и текст"`
}

type addonAnnotationsOutput struct{ Body AddonAnnotations }

type putAnnotationsInput struct {
	AddonHintLang
	ID   int64 `path:"id" minimum:"1" doc:"id подписки"`
	Body struct {
		_           struct{}          `additionalProperties:"true"`
		Annotations map[string]string `json:"annotations" doc:"Весь набор: до 20 ключей из a-z, 0-9 и _ длиной до 32 знаков, значение — до 256 байт"`
	}
}

func (h *handlers) registerAddonAnnotations() {
	huma.Register(h.api, accountOperation("get-user-annotations", annotationsPath, "Свои пометки аддона на подписке",
		"Только на слушателе аддонов. Пометок других аддонов в ответе нет."), h.getUserAnnotations)
	put := accountAct("put-user-annotations", http.MethodPut, annotationsPath, "Заменить свои пометки на подписке",
		"Только на слушателе аддонов. Ключ, которого нет в теле, удаляется. В сегменте ключ `tier` — это `x.<ns>.tier`.")
	put.DefaultStatus = http.StatusNoContent
	huma.Register(h.api, put, h.putUserAnnotations)
}

func (h *handlers) getUserAnnotations(ctx context.Context, in *addonUserStateInput) (*addonAnnotationsOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	// The selector all opens an id unseen: one that is not there answers as one that is closed.
	if _, err := h.d.Users.Get(ctx, in.ID); errors.Is(err, domain.ErrNotFound) {
		return nil, noSubscription(in.lang)
	} else if err != nil {
		return nil, err
	}
	set, err := v3store.AnnotationsOf(ctx, h.d.Store.Q, p.IID, in.ID)
	if err != nil {
		return nil, err
	}
	return &addonAnnotationsOutput{Body: AddonAnnotations{Annotations: set}}, nil
}

func (h *handlers) putUserAnnotations(ctx context.Context, in *putAnnotationsInput) (*struct{}, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	if err := spec.CheckAnnotations(in.Body.Annotations); err != nil {
		return nil, fieldErr("body.annotations", err.Error())
	}
	return nil, h.d.Store.Tx(ctx, func(q *db.Queries) error {
		held, err := q.LockFilterUsers(ctx, []int64{in.ID})
		if err != nil {
			return err
		}
		if len(held) == 0 {
			return noSubscription(in.lang)
		}
		return v3store.ReplaceAnnotations(ctx, q, p.IID, in.ID, in.Body.Annotations, h.d.Now())
	})
}

func noSubscription(lang spec.Lang) error {
	return localized(account.Refused(account.ErrNotFound), lang)
}
