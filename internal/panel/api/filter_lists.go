package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/filters"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/webhooks"
)

// The ingress lists (internal/panel/filters/lists.go): plain-text lists of the networks
// scanners come from, which the panel downloads and the nodes refuse with the ingress filter's
// deny list. Every operation is the session's: an address has the panel download from where it
// says, and a list decides who cannot connect to the nodes. The journal names a list's host
// alone (webhooks.Host): an address may carry a token.

// IngressListView is a list with how its downloads go.
type IngressListView struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	URL          string     `json:"url"`
	Enabled      bool       `json:"enabled" doc:"Выключенный список ноды не применяют, панель его не скачивает"`
	Count        int        `json:"count" doc:"Сетей в последней удачной загрузке, объединённых: столько список добавляет в запрет"`
	Skipped      int        `json:"skipped" doc:"Строк последней удачной загрузки, которые не взяты: не сеть или сеть шире /8 (у IPv6 шире /16)"`
	FetchedAt    *time.Time `json:"fetched_at,omitempty" doc:"Последняя удачная загрузка; нет — её ещё не было"`
	CheckedAt    *time.Time `json:"checked_at,omitempty" doc:"Последняя попытка, удачная или нет"`
	Error        string     `json:"error,omitempty" enum:"address_blocked,dns,refused,timeout,tls,redirect,status,too_big,format,too_many,too_wide,total,total_wide,network" doc:"Почему последняя попытка не удалась; сети прошлой удачной загрузки остаются в силе. После удачной пусто"`
	ResponseCode int        `json:"response_code" doc:"HTTP-статус последнего ответа; 0 — ответа не было"`
	CreatedAt    time.Time  `json:"created_at"`
}

type IngressListsView struct {
	Items        []IngressListView `json:"items"`
	State        string            `json:"state" enum:"applied,ingress_off,allow_list" doc:"applied — ноды запрещают сети включённых списков; ingress_off — входящий фильтр выключен, списки ждут его включения; allow_list — входящий фильтр разрешает только свои сети, списки не применяются"`
	Total        int               `json:"total" doc:"Сетей во включённых списках вместе"`
	Limit        int               `json:"limit" doc:"Сколько списков можно завести"`
	MaxNetworks  int               `json:"max_networks" doc:"Сколько сетей можно взять из одного списка"`
	MaxTotal     int               `json:"max_total" doc:"Сколько сетей можно во включённых списках вместе"`
	RefreshHours int               `json:"refresh_hours" doc:"Как часто панель скачивает списки заново, часов"`
}

type ingressListsOutput struct{ Body IngressListsView }
type ingressListOutput struct{ Body IngressListView }

type ingressListIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type createIngressListInput struct {
	Body struct {
		Name    string `json:"name" minLength:"1" maxLength:"60" doc:"Название для списка"`
		URL     string `json:"url" minLength:"1" maxLength:"2048" doc:"https:// и адрес текстового списка: сеть или адрес на строку, комментарии после # или ;. Адреса этого сервера и его сети панель не принимает"`
		Enabled *bool  `json:"enabled,omitempty" doc:"Не задано — включён: панель скачает его сразу"`
	}
}

type patchIngressListInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name    *string `json:"name,omitempty" minLength:"1" maxLength:"60"`
		URL     *string `json:"url,omitempty" minLength:"1" maxLength:"2048" doc:"Другой адрес — другой список: прошлая загрузка удаляется, новая начинается сразу"`
		Enabled *bool   `json:"enabled,omitempty" doc:"Включить можно, пока сетей во включённых списках не больше max_total и вместе они закрывают не больше восьмой части интернета"`
	}
}

func (h *handlers) registerIngressLists() {
	op := sessionOps("filters")
	huma.Register(h.api, op("list-ingress-lists", http.MethodGet, "/api/v1/filters/lists", "Списки сканеров для входящего фильтра", 0), h.listIngressLists)
	huma.Register(h.api, op("create-ingress-list", http.MethodPost, "/api/v1/filters/lists", "Добавить список сканеров: включённый панель скачивает сразу", http.StatusCreated), h.createIngressList)
	huma.Register(h.api, op("update-ingress-list", http.MethodPatch, "/api/v1/filters/lists/{id}", "Изменить список сканеров", 0), h.updateIngressList)
	huma.Register(h.api, op("delete-ingress-list", http.MethodDelete, "/api/v1/filters/lists/{id}", "Удалить список сканеров", http.StatusNoContent), h.deleteIngressList)
	huma.Register(h.api, op("refresh-ingress-list", http.MethodPost, "/api/v1/filters/lists/{id}/refresh",
		"Скачать список сейчас: ответ после попытки, удачной или нет (error)", 0), h.refreshIngressList)
}

func ingressListView(r db.IngressList) IngressListView {
	at := func(unix int64) *time.Time { return store.TimePtr(sql.NullInt64{Int64: unix, Valid: unix != 0}) }
	return IngressListView{ID: r.ID, Name: r.Name, URL: r.Url, Enabled: r.Enabled, Count: int(r.NetworkCount), Skipped: int(r.Skipped),
		FetchedAt: at(r.FetchedAt), CheckedAt: at(r.CheckedAt), Error: r.LastError, ResponseCode: int(r.ResponseCode), CreatedAt: store.Time(r.CreatedAt)}
}

// ingressListErr is what the lists refused with, as the API answers it; anything else is the
// server's own trouble and passes on.
func ingressListErr(err error) error {
	switch {
	case errors.Is(err, filters.ErrListNotFound):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, filters.ErrListName):
		return fieldErr("body.name", "name_blank")
	case errors.Is(err, filters.ErrListURLScheme):
		return fieldErr("body.url", "ingress_list_url_https")
	case errors.Is(err, filters.ErrListURLLocal):
		return fieldErr("body.url", "ingress_list_url_local")
	case errors.Is(err, filters.ErrListURL):
		return fieldErr("body.url", "ingress_list_url")
	case errors.Is(err, filters.ErrListURLTaken):
		return fieldErr("body.url", "ingress_list_url_taken")
	case errors.Is(err, filters.ErrListTotal):
		return fieldErr("body.enabled", "ingress_list_total")
	case errors.Is(err, filters.ErrListWide):
		return fieldErr("body.enabled", "ingress_list_total_wide")
	case errors.Is(err, filters.ErrListLimit):
		return refusal("ingress_list_limit")
	}
	return err
}

func (h *handlers) listIngressLists(ctx context.Context, _ *struct{}) (*ingressListsOutput, error) {
	rows, err := h.d.IngressLists.List(ctx)
	if err != nil {
		return nil, err
	}
	c, err := filters.Load(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	v := IngressListsView{Items: make([]IngressListView, 0, len(rows)), State: c.Ingress.ListsState(), Limit: filters.MaxLists,
		MaxNetworks: filters.MaxListNetworks, MaxTotal: filters.MaxListsNetworks, RefreshHours: int(filters.RefreshEvery / time.Hour)}
	for _, r := range rows {
		v.Items = append(v.Items, ingressListView(r))
		if r.Enabled {
			v.Total += int(r.NetworkCount)
		}
	}
	return &ingressListsOutput{Body: v}, nil
}

func (h *handlers) createIngressList(ctx context.Context, in *createIngressListInput) (*ingressListOutput, error) {
	b := in.Body
	row, err := h.d.IngressLists.Create(ctx, filters.ListInput{Name: b.Name, URL: b.URL, Enabled: b.Enabled == nil || *b.Enabled})
	if err != nil {
		return nil, ingressListErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "filters.list.create", "ingress_list", strconv.FormatInt(row.ID, 10),
		map[string]any{"name": row.Name, "host": webhooks.Host(row.Url), "enabled": row.Enabled})
	return &ingressListOutput{Body: ingressListView(row)}, nil
}

func (h *handlers) updateIngressList(ctx context.Context, in *patchIngressListInput) (*ingressListOutput, error) {
	b := in.Body
	row, err := h.d.IngressLists.Update(ctx, in.ID, filters.ListPatch{Name: b.Name, URL: b.URL, Enabled: b.Enabled})
	if err != nil {
		return nil, ingressListErr(err)
	}
	details := map[string]any{"host": webhooks.Host(row.Url), "enabled": row.Enabled}
	if b.Name != nil {
		details["name"] = row.Name
	}
	if b.URL != nil {
		details["url_set"] = true
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "filters.list.update", "ingress_list", strconv.FormatInt(row.ID, 10), details)
	return &ingressListOutput{Body: ingressListView(row)}, nil
}

func (h *handlers) deleteIngressList(ctx context.Context, in *ingressListIDInput) (*struct{}, error) {
	if err := h.d.IngressLists.Delete(ctx, in.ID); err != nil {
		return nil, ingressListErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "filters.list.delete", "ingress_list", strconv.FormatInt(in.ID, 10), nil)
	return nil, nil
}

func (h *handlers) refreshIngressList(ctx context.Context, in *ingressListIDInput) (*ingressListOutput, error) {
	row, err := h.d.IngressLists.Refresh(ctx, in.ID)
	if err != nil {
		return nil, ingressListErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "filters.list.refresh", "ingress_list", strconv.FormatInt(row.ID, 10),
		map[string]any{"host": webhooks.Host(row.Url), "networks": row.NetworkCount, "error": row.LastError, "status": row.ResponseCode})
	return &ingressListOutput{Body: ingressListView(row)}, nil
}
