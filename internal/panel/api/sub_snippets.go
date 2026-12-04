package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	submodel "mikan/internal/sub/model"
)

var snippetSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// SubSnippetView is a reusable named snippet for subscription templates.
type SubSnippetView struct {
	ID          int64     `json:"id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Core        string    `json:"core" enum:"all,mihomo,singbox,xray"`
	Description string    `json:"description"`
	Placeholder string    `json:"placeholder" doc:"Подстановка для использования в шаблоне: {{snippet:<slug>}}"`
	Body        string    `json:"body" doc:"Текст сниппета; пусто, если секреты скрыты от этого ключа/оператора"`
	Hidden      bool      `json:"hidden,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type subSnippetsOutput struct{ Body []SubSnippetView }
type subSnippetOutput struct{ Body SubSnippetView }

type listSubSnippetsInput struct {
	Core string `query:"core" enum:",all,mihomo,singbox,xray"`
}

type subSnippetIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type createSubSnippetInput struct {
	Body struct {
		Slug        string `json:"slug" minLength:"1" maxLength:"64"`
		Name        string `json:"name" minLength:"1" maxLength:"80"`
		Core        string `json:"core" enum:"all,mihomo,singbox,xray"`
		Description string `json:"description,omitempty" maxLength:"300"`
		Body        string `json:"body" minLength:"1" maxLength:"262144"`
	}
}

type patchSubSnippetInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Slug        *string `json:"slug,omitempty" minLength:"1" maxLength:"64"`
		Name        *string `json:"name,omitempty" minLength:"1" maxLength:"80"`
		Core        *string `json:"core,omitempty" enum:"all,mihomo,singbox,xray"`
		Description *string `json:"description,omitempty" maxLength:"300"`
		Body        *string `json:"body,omitempty" minLength:"1" maxLength:"262144"`
	}
}

func (h *handlers) registerSubSnippets() {
	tags := []string{"sub-templates"}
	op := sessionOps("sub-templates")
	huma.Register(h.api, huma.Operation{OperationID: "list-sub-snippets", Method: http.MethodGet, Path: "/api/v1/sub-snippets", Summary: "Сниппеты для шаблонов подписки", Tags: tags}, h.listSubSnippets)
	huma.Register(h.api, op("create-sub-snippet", http.MethodPost, "/api/v1/sub-snippets", "Создать сниппет для шаблонов подписки", http.StatusCreated), h.createSubSnippet)
	huma.Register(h.api, op("update-sub-snippet", http.MethodPatch, "/api/v1/sub-snippets/{id}", "Изменить сниппет", 0), h.updateSubSnippet)
	huma.Register(h.api, op("delete-sub-snippet", http.MethodDelete, "/api/v1/sub-snippets/{id}", "Удалить сниппет", http.StatusNoContent), h.deleteSubSnippet)
}

func (h *handlers) viewSubSnippet(ctx context.Context, r db.SubSnippet) SubSnippetView {
	v := SubSnippetView{
		ID:          r.ID,
		Slug:        r.Slug,
		Name:        r.Name,
		Core:        r.Core,
		Description: r.Description,
		Placeholder: subsrc.SnippetPlaceholder(r.Slug),
		Body:        r.Body,
		UpdatedAt:   store.Time(r.UpdatedAt),
	}
	if hidesSecrets(ctx) {
		v.Body, v.Hidden = "", true
	}
	return v
}

func (h *handlers) listSubSnippets(ctx context.Context, in *listSubSnippetsInput) (*subSnippetsOutput, error) {
	rows, err := h.d.Store.Q.ListSubSnippets(ctx)
	if err != nil {
		return nil, err
	}
	out := &subSnippetsOutput{Body: make([]SubSnippetView, 0, len(rows))}
	for _, r := range rows {
		if in.Core != "" && in.Core != "all" && r.Core != "all" && r.Core != in.Core {
			continue
		}
		out.Body = append(out.Body, h.viewSubSnippet(ctx, r))
	}
	return out, nil
}

var errSnippetStale = errors.New("snippet_stale")

const snippetWriteTries = 3

func (h *handlers) createSubSnippet(ctx context.Context, in *createSubSnippetInput) (*subSnippetOutput, error) {
	b := in.Body
	slug := strings.ToLower(strings.TrimSpace(b.Slug))
	if !snippetSlugRe.MatchString(slug) {
		return nil, fieldErr("body.slug", "snippet_slug_bad")
	}
	name := strings.TrimSpace(b.Name)
	if name == "" {
		return nil, fieldErr("body.name", "bad_name")
	}
	if err := checkTemplateSize(b.Body); err != nil {
		return nil, err
	}
	if strings.TrimSpace(b.Body) == "" {
		return nil, fieldErr("body.body", "template_empty")
	}
	var row db.SubSnippet
	for range snippetWriteTries {
		snapSnippets, err := h.d.Store.Q.ListSubSnippets(ctx)
		if err != nil {
			return nil, err
		}
		snapTpls, err := h.d.Store.Q.ListSubTemplates(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.checkSnippetChange(ctx, 0, "", slug, b.Core, b.Body, snapSnippets, snapTpls); err != nil {
			return nil, err
		}
		now := h.d.Now().Unix()
		err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
			curSnippets, err := q.ListSubSnippets(ctx)
			if err != nil {
				return err
			}
			curTpls, err := q.ListSubTemplates(ctx)
			if err != nil {
				return err
			}
			if !snippetSnapshotMatch(snapSnippets, curSnippets, snapTpls, curTpls) {
				return errSnippetStale
			}
			row, err = q.CreateSubSnippet(ctx, db.CreateSubSnippetParams{
				Slug:        slug,
				Name:        name,
				Core:        b.Core,
				Description: strings.TrimSpace(b.Description),
				Body:        b.Body,
				CreatedAt:   now,
				UpdatedAt:   now,
			})
			return err
		})
		if errors.Is(err, errSnippetStale) {
			continue
		}
		if store.IsUnique(err) {
			return nil, huma.Error409Conflict("name_in_use", &huma.ErrorDetail{Location: "body.slug", Message: "name_in_use"})
		}
		if err != nil {
			return nil, err
		}
		settings.Touch()
		h.audit(ctx, sessionOf(ctx).AdminID, "sub_snippet.create", "sub_snippet", strconv.FormatInt(row.ID, 10), map[string]any{"slug": row.Slug, "core": row.Core})
		return &subSnippetOutput{Body: h.viewSubSnippet(ctx, row)}, nil
	}
	return nil, huma.Error409Conflict("snippet_changed")
}

func (h *handlers) updateSubSnippet(ctx context.Context, in *patchSubSnippetInput) (*subSnippetOutput, error) {
	b := in.Body
	if b.Slug != nil {
		if !snippetSlugRe.MatchString(strings.ToLower(strings.TrimSpace(*b.Slug))) {
			return nil, fieldErr("body.slug", "snippet_slug_bad")
		}
	}
	if b.Name != nil && strings.TrimSpace(*b.Name) == "" {
		return nil, fieldErr("body.name", "bad_name")
	}
	if b.Body != nil {
		if err := checkTemplateSize(*b.Body); err != nil {
			return nil, err
		}
		if strings.TrimSpace(*b.Body) == "" {
			return nil, fieldErr("body.body", "template_empty")
		}
	}
	var row db.SubSnippet
	for range snippetWriteTries {
		snapSnippets, err := h.d.Store.Q.ListSubSnippets(ctx)
		if err != nil {
			return nil, err
		}
		snapTpls, err := h.d.Store.Q.ListSubTemplates(ctx)
		if err != nil {
			return nil, err
		}
		var cur db.SubSnippet
		found := false
		for _, s := range snapSnippets {
			if s.ID == in.ID {
				cur, found = s, true
				break
			}
		}
		if !found {
			return nil, huma.Error404NotFound("not_found")
		}
		slug, name, core, desc, body := cur.Slug, cur.Name, cur.Core, cur.Description, cur.Body
		if b.Slug != nil {
			slug = strings.ToLower(strings.TrimSpace(*b.Slug))
		}
		if b.Name != nil {
			name = strings.TrimSpace(*b.Name)
		}
		if b.Core != nil {
			core = *b.Core
		}
		if b.Description != nil {
			desc = strings.TrimSpace(*b.Description)
		}
		if b.Body != nil {
			body = *b.Body
		}
		if slug != cur.Slug || (core != cur.Core && core != "all") {
			if usedBy := snippetRefsFrom(snapTpls, snapSnippets, cur.ID, cur.Slug, core, slug != cur.Slug); len(usedBy) > 0 {
				return nil, huma.Error409Conflict("snippet_in_use", &huma.ErrorDetail{Location: "body.slug", Message: "snippet_in_use", Value: strings.Join(usedBy, ", ")})
			}
		}
		if err := h.checkSnippetChange(ctx, cur.ID, cur.Slug, slug, core, body, snapSnippets, snapTpls); err != nil {
			return nil, err
		}
		now := h.d.Now().Unix()
		var conflicts []string
		err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
			txCur, err := q.GetSubSnippet(ctx, in.ID)
			if err != nil {
				return err
			}
			if txCur.UpdatedAt != cur.UpdatedAt || txCur.Slug != cur.Slug || txCur.Name != cur.Name || txCur.Description != cur.Description || txCur.Core != cur.Core || txCur.Body != cur.Body {
				return errSnippetStale
			}
			curSnippets, err := q.ListSubSnippets(ctx)
			if err != nil {
				return err
			}
			curTpls, err := q.ListSubTemplates(ctx)
			if err != nil {
				return err
			}
			if !snippetSnapshotMatch(snapSnippets, curSnippets, snapTpls, curTpls) {
				return errSnippetStale
			}
			if slug != txCur.Slug || (core != txCur.Core && core != "all") {
				if usedBy := snippetRefsFrom(curTpls, curSnippets, txCur.ID, txCur.Slug, core, slug != txCur.Slug); len(usedBy) > 0 {
					conflicts = usedBy
					return huma.Error409Conflict("snippet_in_use", &huma.ErrorDetail{Location: "body.slug", Message: "snippet_in_use", Value: strings.Join(usedBy, ", ")})
				}
			}
			row, err = q.UpdateSubSnippet(ctx, db.UpdateSubSnippetParams{
				ID:          txCur.ID,
				Slug:        slug,
				Name:        name,
				Core:        core,
				Description: desc,
				Body:        body,
				UpdatedAt:   now,
			})
			return err
		})
		if errors.Is(err, errSnippetStale) {
			continue
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("not_found")
		}
		if len(conflicts) > 0 {
			return nil, err
		}
		if store.IsUnique(err) {
			return nil, huma.Error409Conflict("name_in_use", &huma.ErrorDetail{Location: "body.slug", Message: "name_in_use"})
		}
		if err != nil {
			return nil, err
		}
		settings.Touch()
		h.audit(ctx, sessionOf(ctx).AdminID, "sub_snippet.update", "sub_snippet", strconv.FormatInt(row.ID, 10), map[string]any{"slug": row.Slug, "core": row.Core})
		return &subSnippetOutput{Body: h.viewSubSnippet(ctx, row)}, nil
	}
	return nil, huma.Error409Conflict("snippet_changed")
}

func (h *handlers) deleteSubSnippet(ctx context.Context, in *subSnippetIDInput) (*struct{}, error) {
	var cur db.SubSnippet
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		cur, err = q.GetSubSnippet(ctx, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("not_found")
		}
		if err != nil {
			return err
		}
		tpls, err := q.ListSubTemplates(ctx)
		if err != nil {
			return err
		}
		others, err := q.ListSubSnippets(ctx)
		if err != nil {
			return err
		}
		if usedBy := snippetRefsFrom(tpls, others, cur.ID, cur.Slug, "", true); len(usedBy) > 0 {
			return huma.Error409Conflict("snippet_in_use", &huma.ErrorDetail{Location: "path.id", Message: "snippet_in_use", Value: strings.Join(usedBy, ", ")})
		}
		n, err := q.DeleteSubSnippet(ctx, in.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return huma.Error404NotFound("not_found")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	settings.Touch()
	h.audit(ctx, sessionOf(ctx).AdminID, "sub_snippet.delete", "sub_snippet", strconv.FormatInt(in.ID, 10), map[string]any{"slug": cur.Slug})
	return nil, nil
}

// snippetRefsFrom returns names of templates (or other snippets) still referencing slug.
func snippetRefsFrom(tpls []db.SubTemplate, others []db.SubSnippet, selfID int64, slug, nextCore string, breakingAll bool) []string {
	var usedBy []string
	for _, t := range tpls {
		if !subsrc.SnippetRefUsed(t.Body, slug) {
			continue
		}
		if breakingAll || (nextCore != "all" && t.Core != nextCore) {
			usedBy = append(usedBy, t.Name)
		}
	}
	for _, s := range others {
		if s.ID == selfID || !subsrc.SnippetRefUsed(s.Body, slug) {
			continue
		}
		if breakingAll || (nextCore != "all" && s.Core != nextCore) {
			usedBy = append(usedBy, s.Name)
		}
	}
	return usedBy
}

func snippetSnapshotMatch(aSnip, bSnip []db.SubSnippet, aTpl, bTpl []db.SubTemplate) bool {
	if len(aSnip) != len(bSnip) || len(aTpl) != len(bTpl) {
		return false
	}
	for i := range aSnip {
		if aSnip[i].ID != bSnip[i].ID || aSnip[i].Slug != bSnip[i].Slug || aSnip[i].Name != bSnip[i].Name || aSnip[i].Description != bSnip[i].Description || aSnip[i].Core != bSnip[i].Core || aSnip[i].Body != bSnip[i].Body || aSnip[i].UpdatedAt != bSnip[i].UpdatedAt {
			return false
		}
	}
	for i := range aTpl {
		if aTpl[i].ID != bTpl[i].ID || aTpl[i].Core != bTpl[i].Core || aTpl[i].Body != bTpl[i].Body || aTpl[i].UpdatedAt != bTpl[i].UpdatedAt {
			return false
		}
	}
	return true
}

// checkSnippetChange verifies that creating or updating a snippet does not introduce cycles,
// dangling snippet references, size overflows, or invalid YAML/JSON in templates that use it.
func (h *handlers) checkSnippetChange(ctx context.Context, selfID int64, prevSlug, slug, core, body string, existing []db.SubSnippet, tpls []db.SubTemplate) error {
	proposed := make([]db.SubSnippet, 0, len(existing)+1)
	replaced := false
	for _, r := range existing {
		if selfID != 0 && r.ID == selfID {
			r.Slug, r.Core, r.Body = slug, core, body
			replaced = true
		}
		proposed = append(proposed, r)
	}
	if !replaced {
		proposed = append(proposed, db.SubSnippet{ID: selfID, Slug: slug, Core: core, Body: body})
	}
	if _, err := subsrc.ExpandSnippets(body, subsrc.FilterSnippetsByCore(proposed, core)); err != nil {
		var te *submodel.TemplateError
		if errors.As(err, &te) {
			return fieldErrValue("body.body", te.Code, te.Detail)
		}
		return err
	}
	for _, s := range proposed {
		if (selfID != 0 && s.ID == selfID) || s.Body == "" || !strings.Contains(s.Body, "{{snippet:") {
			continue
		}
		_, beforeErr := subsrc.ExpandSnippets(s.Body, subsrc.FilterSnippetsByCore(existing, s.Core))
		if _, afterErr := subsrc.ExpandSnippets(s.Body, subsrc.FilterSnippetsByCore(proposed, s.Core)); afterErr != nil {
			if beforeErr == nil || (prevSlug != "" && subsrc.SnippetRefUsed(s.Body, prevSlug)) || subsrc.SnippetRefUsed(s.Body, slug) {
				var te *submodel.TemplateError
				if errors.As(afterErr, &te) {
					return fieldErrValue("body.body", te.Code, te.Detail)
				}
				return afterErr
			}
		}
	}
	for _, t := range tpls {
		if t.Body == "" || !strings.Contains(t.Body, "{{snippet:") {
			continue
		}
		beforeExpanded, beforeErr := subsrc.ExpandSnippets(t.Body, subsrc.FilterSnippetsByCore(existing, t.Core))
		afterExpanded, afterErr := subsrc.ExpandSnippets(t.Body, subsrc.FilterSnippetsByCore(proposed, t.Core))
		if afterErr != nil {
			if beforeErr == nil || (prevSlug != "" && subsrc.SnippetRefUsed(t.Body, prevSlug)) || subsrc.SnippetRefUsed(t.Body, slug) {
				var te *submodel.TemplateError
				if errors.As(afterErr, &te) {
					return fieldErrValue("body.body", te.Code, te.Detail)
				}
				return afterErr
			}
			continue
		}
		if beforeErr == nil && beforeExpanded == afterExpanded {
			continue
		}
		if h.d.CheckTemplate != nil {
			err := h.d.CheckTemplate(ctx, submodel.Core(t.Core), afterExpanded)
			var te *submodel.TemplateError
			switch {
			case errors.As(err, &te):
				return fieldErrValue("body.body", te.Code, te.Detail)
			case errors.Is(err, submodel.ErrNoProxies):
			case err != nil:
				return err
			}
		}
	}
	return nil
}
