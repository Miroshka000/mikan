package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// NodeProfileView is a reusable set of connection templates that can be applied to nodes.
type NodeProfileView struct {
	ID          int64                `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Items       []domain.ProfileItem `json:"items"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
}

type nodeProfilesOutput struct{ Body []NodeProfileView }
type nodeProfileOutput struct{ Body NodeProfileView }

type nodeProfileIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type createNodeProfileInput struct {
	Body struct {
		Name        string               `json:"name" minLength:"1" maxLength:"100"`
		Description string               `json:"description,omitempty" maxLength:"300"`
		Items       []domain.ProfileItem `json:"items" minItems:"1" maxItems:"30"`
	}
}

type patchNodeProfileInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name        *string               `json:"name,omitempty" minLength:"1" maxLength:"100"`
		Description *string               `json:"description,omitempty" maxLength:"300"`
		Items       *[]domain.ProfileItem `json:"items,omitempty" minItems:"1" maxItems:"30"`
	}
}

type applyNodeProfileInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		NodeIDs []int64 `json:"node_ids" minItems:"1" maxItems:"200" doc:"Ноды, к которым применить профиль, каждая один раз"`
		Replace bool    `json:"replace,omitempty" doc:"Удалить незанятые подключения на нодах перед применением профиля"`
	}
}

type applyNodeProfileOutput struct {
	Body struct {
		Results []domain.NodeApplyOutcome `json:"results"`
	}
}

func (h *handlers) registerNodeProfiles() {
	tags := []string{"node"}
	op := sessionOps("node")
	huma.Register(h.api, huma.Operation{OperationID: "list-node-profiles", Method: http.MethodGet, Path: "/api/v1/node-profiles", Summary: "Профили подключений для нод", Tags: tags}, h.listNodeProfiles)
	huma.Register(h.api, op("create-node-profile", http.MethodPost, "/api/v1/node-profiles", "Создать профиль подключений", http.StatusCreated), h.createNodeProfile)
	huma.Register(h.api, op("update-node-profile", http.MethodPatch, "/api/v1/node-profiles/{id}", "Изменить профиль подключений", 0), h.updateNodeProfile)
	huma.Register(h.api, op("delete-node-profile", http.MethodDelete, "/api/v1/node-profiles/{id}", "Удалить профиль подключений", http.StatusNoContent), h.deleteNodeProfile)
	huma.Register(h.api, op("apply-node-profile", http.MethodPost, "/api/v1/node-profiles/{id}/apply", "Применить профиль подключений к нодам", 0), h.applyNodeProfile)
}

// viewNodeProfile is a profile as the API shows it: a reader that may not see the panel's
// secrets (hidesSecrets) gets the items' keys as proto.Hidden, as it gets an inbound's.
func viewNodeProfile(ctx context.Context, row db.NodeProfile) NodeProfileView {
	items, _ := domain.DecodeProfileItems(row.Items)
	if items == nil {
		items = []domain.ProfileItem{}
	}
	if hidesSecrets(ctx) {
		domain.RedactProfileItems(items)
	}
	return NodeProfileView{
		ID:          row.ID,
		Name:        row.Name,
		Description: row.Description,
		Items:       items,
		CreatedAt:   store.Time(row.CreatedAt),
		UpdatedAt:   store.Time(row.UpdatedAt),
	}
}

func (h *handlers) listNodeProfiles(ctx context.Context, _ *struct{}) (*nodeProfilesOutput, error) {
	rows, err := h.d.Store.Q.ListNodeProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := &nodeProfilesOutput{Body: make([]NodeProfileView, 0, len(rows))}
	for _, r := range rows {
		out.Body = append(out.Body, viewNodeProfile(ctx, r))
	}
	return out, nil
}

func (h *handlers) createNodeProfile(ctx context.Context, in *createNodeProfileInput) (*nodeProfileOutput, error) {
	b := in.Body
	name := strings.TrimSpace(b.Name)
	if name == "" {
		return nil, fieldErr("body.name", "bad_name")
	}
	encoded, err := domain.EncodeProfileItems(b.Items)
	if err != nil {
		return nil, profileError(err)
	}
	now := h.d.Now().Unix()
	row, err := h.d.Store.Q.CreateNodeProfile(ctx, db.CreateNodeProfileParams{
		Name:        name,
		Description: strings.TrimSpace(b.Description),
		Items:       encoded,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	if store.IsUnique(err) {
		return nil, huma.Error409Conflict("name_in_use", &huma.ErrorDetail{Location: "body.name", Message: "name_in_use"})
	}
	if err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node_profile.create", "node_profile", strconv.FormatInt(row.ID, 10), map[string]any{"name": row.Name})
	return &nodeProfileOutput{Body: viewNodeProfile(ctx, row)}, nil
}

func (h *handlers) updateNodeProfile(ctx context.Context, in *patchNodeProfileInput) (*nodeProfileOutput, error) {
	cur, err := h.d.Store.Q.GetNodeProfile(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("not_found")
	}
	if err != nil {
		return nil, err
	}
	name, desc, itemsRaw := cur.Name, cur.Description, cur.Items
	b := in.Body
	if b.Name != nil {
		name = strings.TrimSpace(*b.Name)
		if name == "" {
			return nil, fieldErr("body.name", "bad_name")
		}
	}
	if b.Description != nil {
		desc = strings.TrimSpace(*b.Description)
	}
	if b.Items != nil {
		itemsRaw, err = domain.EncodeProfileItems(*b.Items)
		if err != nil {
			return nil, profileError(err)
		}
	}
	row, err := h.d.Store.Q.UpdateNodeProfile(ctx, db.UpdateNodeProfileParams{
		ID:          cur.ID,
		Name:        name,
		Description: desc,
		Items:       itemsRaw,
		UpdatedAt:   h.d.Now().Unix(),
	})
	if store.IsUnique(err) {
		return nil, huma.Error409Conflict("name_in_use", &huma.ErrorDetail{Location: "body.name", Message: "name_in_use"})
	}
	if err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node_profile.update", "node_profile", strconv.FormatInt(row.ID, 10), map[string]any{"name": row.Name})
	return &nodeProfileOutput{Body: viewNodeProfile(ctx, row)}, nil
}

func (h *handlers) deleteNodeProfile(ctx context.Context, in *nodeProfileIDInput) (*struct{}, error) {
	n, err := h.d.Store.Q.DeleteNodeProfile(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, huma.Error404NotFound("not_found")
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "node_profile.delete", "node_profile", strconv.FormatInt(in.ID, 10), nil)
	return nil, nil
}

func (h *handlers) applyNodeProfile(ctx context.Context, in *applyNodeProfileInput) (*applyNodeProfileOutput, error) {
	if err := eachOnce("body.node_ids", in.Body.NodeIDs); err != nil {
		return nil, err
	}
	results, err := domain.ApplyNodeProfile(ctx, h.d.Store, h.d.Inbounds, in.ID, in.Body.NodeIDs, in.Body.Replace)
	if errors.Is(err, domain.ErrUnknownProfile) {
		return nil, huma.Error404NotFound("not_found")
	}
	if err != nil {
		return nil, profileError(err)
	}
	for i := range results {
		h.wordOutcome(&results[i])
	}
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "node_profile.apply", "node_profile", strconv.FormatInt(in.ID, 10), map[string]any{"node_ids": in.Body.NodeIDs, "replace": in.Body.Replace})
	out := &applyNodeProfileOutput{}
	out.Body.Results = results
	return out, nil
}

// wordOutcome says why a node got nothing of a profile as the API refuses the same inbound
// alone: the code, and the value its text names. What is no refusal (the store, the network)
// goes to the log and to the admin as internal: its text may hold what the panel does not
// show, as hideInternal keeps it out of a 500.
func (h *handlers) wordOutcome(r *domain.NodeApplyOutcome) {
	if r.Err == nil {
		return
	}
	var m *huma.ErrorModel
	if !errors.As(inboundError(r.Err, false), &m) || m.Status >= http.StatusInternalServerError {
		h.d.Log.Error("node profile: apply", "node", r.NodeID, "err", r.Err)
		r.Error = "internal"
		return
	}
	r.Error = m.Detail
	if len(m.Errors) > 0 && m.Errors[0].Message != "" {
		r.Error = m.Errors[0].Message
		if v := m.Errors[0].Value; v != nil {
			r.ErrorValue = fmt.Sprint(v)
		}
	}
}

func profileError(err error) error {
	switch {
	case errors.Is(err, domain.ErrProfileEmpty):
		return fieldErr("body.items", "profile_empty")
	case errors.Is(err, domain.ErrProfileHidden):
		return fieldErr("body.items", "profile_secret_hidden")
	}
	return inboundError(err, false)
}
