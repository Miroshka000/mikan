package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
)

// Sections of servers (#347): named blocks of the subscriptions' servers in an order of their
// own (domain/sections.go). A server is put in one with the order of the servers (sub_order.go)
// or with its address for clients (inbound_hosts.go). The subscriptions' config holds the
// sections, so every change of them is told to it (settings.Touch).

// SectionView is a section of servers.
type SectionView struct {
	ID     int64  `json:"id"`
	Name   string `json:"name" doc:"Заголовок раздела у клиентов; в Clash и sing-box это имя его группы"`
	Prefix string `json:"prefix" doc:"Префикс перед именами серверов раздела в ссылках и Xray JSON, где групп нет; пустая строка, если префикса нет"`
}

type sectionsOutput struct{ Body []SectionView }
type sectionOutput struct{ Body SectionView }

type sectionIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type createSectionInput struct {
	Body struct {
		Name   string `json:"name" minLength:"1" maxLength:"48" doc:"Правила те же, что у имени группы в Clash: без запятых и кавычек, не встроенное имя mihomo (DIRECT, REJECT…), не главная группа и не «Авто». Имена разделов не повторяются без учёта регистра"`
		Prefix string `json:"prefix,omitempty" maxLength:"16" doc:"Префикс перед именами серверов раздела в ссылках и Xray JSON, например «⚡ »; сохраняется как введён, вместе с пробелом в конце. Не передан: без префикса"`
	}
}

type patchSectionInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name   *string `json:"name,omitempty" minLength:"1" maxLength:"48" doc:"Не передано: без изменений"`
		Prefix *string `json:"prefix,omitempty" maxLength:"16" doc:"Пустая строка убирает префикс; не передан: без изменений"`
	}
}

type orderSectionsInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"1000" doc:"Все разделы, каждый один раз, в том порядке, в каком они идут у клиентов"`
	}
}

func (h *handlers) registerSections() {
	tags := []string{"inbounds"}
	huma.Register(h.api, huma.Operation{OperationID: "list-sections", Method: http.MethodGet, Path: "/api/v1/sections", Summary: "Разделы серверов в подписке",
		Description: "Разделы по порядку. Клиент видит сначала серверы без раздела, затем разделы со своими серверами: в Clash и sing-box каждый раздел становится своей группой, в ссылках и Xray JSON его префикс стоит перед именами серверов.",
		Tags:        tags}, h.listSections)
	huma.Register(h.api, huma.Operation{OperationID: "create-section", Method: http.MethodPost, Path: "/api/v1/sections", Summary: "Создать раздел серверов",
		Description: "Новый раздел встаёт последним. Серверы попадают в раздел через порядок серверов (section_ids) или через поле section_id адреса подключения.",
		Tags:        tags, DefaultStatus: http.StatusCreated}, h.createSection)
	huma.Register(h.api, huma.Operation{OperationID: "update-section", Method: http.MethodPatch, Path: "/api/v1/sections/{id}", Summary: "Изменить раздел серверов", Tags: tags}, h.updateSection)
	huma.Register(h.api, huma.Operation{OperationID: "order-sections", Method: http.MethodPut, Path: "/api/v1/sections/order", Summary: "Порядок разделов серверов",
		Tags: tags, DefaultStatus: http.StatusNoContent}, h.orderSections)
	huma.Register(h.api, huma.Operation{OperationID: "delete-section", Method: http.MethodDelete, Path: "/api/v1/sections/{id}", Summary: "Удалить раздел: его серверы остаются без раздела",
		Tags: tags, DefaultStatus: http.StatusNoContent}, h.deleteSection)
}

func viewSection(s db.ServerSection) SectionView {
	return SectionView{ID: s.ID, Name: s.Name, Prefix: s.Prefix}
}

func (h *handlers) listSections(ctx context.Context, _ *struct{}) (*sectionsOutput, error) {
	rows, err := h.d.Store.Q.ListServerSections(ctx)
	if err != nil {
		return nil, err
	}
	out := &sectionsOutput{Body: make([]SectionView, 0, len(rows))}
	for _, s := range rows {
		out.Body = append(out.Body, viewSection(s))
	}
	return out, nil
}

func (h *handlers) createSection(ctx context.Context, in *createSectionInput) (*sectionOutput, error) {
	groups, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	row, err := domain.CreateSection(ctx, h.d.Store, groups, domain.SectionInput{Name: in.Body.Name, Prefix: in.Body.Prefix}, h.d.Now())
	if err != nil {
		return nil, sectionError(err)
	}
	settings.Touch()
	h.audit(ctx, sessionOf(ctx).AdminID, "section.create", "section", strconv.FormatInt(row.ID, 10), map[string]any{"name": row.Name, "prefix": row.Prefix})
	return &sectionOutput{Body: viewSection(row)}, nil
}

func (h *handlers) updateSection(ctx context.Context, in *patchSectionInput) (*sectionOutput, error) {
	groups, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	row, err := domain.UpdateSection(ctx, h.d.Store, groups, in.ID, domain.SectionPatch{Name: in.Body.Name, Prefix: in.Body.Prefix})
	if err != nil {
		return nil, sectionError(err)
	}
	settings.Touch()
	h.audit(ctx, sessionOf(ctx).AdminID, "section.update", "section", strconv.FormatInt(row.ID, 10), map[string]any{"name": row.Name, "prefix": row.Prefix})
	return &sectionOutput{Body: viewSection(row)}, nil
}

// orderSections sets the order of the sections: the list must be every section once, so a
// stale page of the admin cannot silently drop or duplicate one.
func (h *handlers) orderSections(ctx context.Context, in *orderSectionsInput) (*struct{}, error) {
	ids := in.Body.IDs
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		all, err := q.ListServerSections(ctx)
		if err != nil {
			return err
		}
		have := make([]int64, len(all))
		for i, s := range all {
			have[i] = s.ID
		}
		return setOrder(ids, have, "section_order_mismatch", func(id, place int64) error {
			return q.SetServerSectionSort(ctx, db.SetServerSectionSortParams{Sort: place, ID: id})
		})
	})
	if err != nil {
		return nil, err
	}
	settings.Touch()
	h.audit(ctx, sessionOf(ctx).AdminID, "section.order", "section", "", map[string]any{"ids": ids})
	return nil, nil
}

func (h *handlers) deleteSection(ctx context.Context, in *sectionIDInput) (*struct{}, error) {
	freed, err := domain.DeleteSection(ctx, h.d.Store, in.ID)
	if err != nil {
		return nil, sectionError(err)
	}
	settings.Touch()
	h.audit(ctx, sessionOf(ctx).AdminID, "section.delete", "section", strconv.FormatInt(in.ID, 10), map[string]any{"hosts": freed})
	return nil, nil
}

// sectionError maps the domain's refusals of a section to the API's: a field's (body.name,
// body.prefix), an unknown section, the limit of them.
func sectionError(err error) error {
	if errors.Is(err, domain.ErrSectionLimit) {
		return huma.Error409Conflict("section_limit")
	}
	return mapDomainErr(err)
}
