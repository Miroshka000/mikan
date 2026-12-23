package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// The subscriptions an addon knows by their ids, in one call (spec §6.5, addon_api.yaml).

type batchGetUsersInput struct {
	Body struct {
		IDs []int64 `json:"ids" maxItems:"100" doc:"id подписок, до 100 за раз"`
	}
}

type batchGetUsersOutput struct {
	Body struct {
		Items []UserView `json:"items" doc:"Подписки по порядку id. Тех, которых нет или которые право не открывает, здесь нет"`
	}
}

func (h *handlers) registerUsersBatchGet() {
	huma.Register(h.api, huma.Operation{OperationID: "batch-get-users", Method: http.MethodPost, Path: "/api/v1/users/batch-get", Summary: "Подписки по списку id",
		Description: "Только на слушателе аддонов.", Tags: []string{"addon"}, Security: []map[string][]string{{}}}, h.batchGetUsers)
}

// batchGetUsers does not tell an id that is closed from one that does not exist: both are left out.
func (h *handlers) batchGetUsers(ctx context.Context, in *batchGetUsersInput) (*batchGetUsersOutput, error) {
	opens, ok := v3auth.ListFilterOf(ctx)
	if !ok {
		return nil, errors.New("batch-get-users: no filter of the grant")
	}
	ids, err := h.openUsersOf(ctx, opens, in.Body.IDs)
	if err != nil {
		return nil, err
	}
	out := &batchGetUsersOutput{}
	if out.Body.Items, err = h.pageViews(ctx, ids); err != nil {
		return nil, err
	}
	return out, nil
}
