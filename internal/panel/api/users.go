package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/torrent"
)

// TelegramLink is the Telegram account that manages a subscription in the bot.
type TelegramLink struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

type UserView struct {
	Telegram      *TelegramLink          `json:"telegram,omitempty" doc:"Только в карточке пользователя"`
	Legacy        *LegacyLinks           `json:"legacy,omitempty" doc:"Старые ссылки подписки из панели, откуда импортирован пользователь. Только в карточке и не для ключа только на чтение: это тоже ссылка"`
	ID            int64                  `json:"id"`
	Name          string                 `json:"name"`
	Account       string                 `json:"account,omitempty" doc:"Только аддонам: ручка acc_… Telegram-аккаунта, к которому привязана подписка, своя у каждой установки; нет поля — подписка не привязана"`
	Contact       string                 `json:"contact"`
	Note          string                 `json:"note"`
	Tags          []string               `json:"tags"`
	State         string                 `json:"state" enum:"active,expiring,limited,expired,disabled"`
	TariffID      *int64                 `json:"tariff_id"`
	TrafficLimit  *int64                 `json:"traffic_limit" doc:"Байты за период; null — без лимита"`
	TrafficExtra  int64                  `json:"traffic_extra" doc:"Байты, оставшиеся в пакетах трафика основного лимита: тратятся после лимита тарифа"`
	UsedUp        int64                  `json:"used_up"`
	UsedDown      int64                  `json:"used_down"`
	TotalUp       int64                  `json:"total_up"`
	TotalDown     int64                  `json:"total_down"`
	DeviceLimit   *int64                 `json:"device_limit"`
	DeviceMode    string                 `json:"device_mode" enum:"bound,online" doc:"Как считается лимит устройств: bound: привязанные устройства (места), online: любое число устройств, считаются только одновременно онлайн"`
	IPLimit       *int64                 `json:"ip_limit" doc:"Лимит одновременных IP в режиме bound; null — без ограничения по IP (в режиме online не используется)"`
	SpeedLimit    *int64                 `json:"speed_limit" doc:"Мбит/с в каждую сторону; null — без ограничения"`
	FUP           domain.UserFUPConfig   `json:"fup" doc:"Переопределение FUP для клиента: inherit, off или custom"`
	Boost         domain.UserBoostConfig `json:"boost" doc:"Переопределение правил автобуста для клиента: inherit, off или custom"`
	SpeedState    SpeedStateView         `json:"speed_state" doc:"Текущее фактическое состояние скорости (обычный режим / FUP / активный буст)"`
	ResetStrategy string                 `json:"reset_strategy" enum:"none,month_start,period" doc:"month_start — раз в месяц: в день оплаты, без него 1-го числа"`
	ResetsAt      *time.Time             `json:"resets_at"`
	ExpiresAt     *time.Time             `json:"expires_at"`
	BillingDay    *int64                 `json:"billing_day" doc:"День месяца, в который заканчивается срок (1–31); null — продление днями"`
	Inbounds      []int64                `json:"inbounds" doc:"Разрешённые подключения; пусто — все"`
	SubURL        string                 `json:"sub_url"`
	Online        bool                   `json:"online"`
	OnlineIPs     []string               `json:"online_ips"`
	BoundDevices  int64                  `json:"bound_devices" doc:"Привязанные устройства: с привязкой это занятые места"`
	OnlineAt      *time.Time             `json:"online_at"`
	TorrentBan    *time.Time             `json:"torrent_ban" doc:"До какого времени действует бан блокировщика торрентов; null — бана нет"`
	Source        string                 `json:"source" enum:"admin,bot,web,trial,free,addon,import" doc:"Откуда пользователь: admin — создан в панели или по ключу API, bot — куплен в боте, web — куплен на сайте, trial — пробный период бота, free — бесплатный тариф из бота или Mini App, addon — создан аддоном, import — перенесён из другой панели. Заполняется при создании, не меняется"`
	FolderID      *int64                 `json:"folder_id" doc:"Папка пользователя; null — вне папок"`
	GroupID       *int64                 `json:"group_id" doc:"Своя группа клиента, заданная в карточке; null — группа его тарифа"`
	// EffectiveGroupID is the group the user is in: its own, or its tariff's.
	EffectiveGroupID *int64 `json:"effective_group_id" doc:"Группа, в которой клиент сейчас: своя (group_id) или его тарифа; null — ни в какой. От неё зависят серверы и адреса, которые он видит"`
	Hidden           bool   `json:"hidden" doc:"Скрыт из списка пользователей. Только прячет строку: подписка, оплата и ноды работают как у всех, счётчики обзора не меняются"`
	// StartsOnConnect: the term waits for the first connection (domain/starts.go).
	StartsOnConnect bool `json:"starts_on_connect" doc:"Срок ждёт первого подключения: до него стоит на месте, expires_at уходит вперёд вместе с часами (обновляется раз в 10 минут), подписка показывает весь срок"`
	// NextTariff is the tariff the subscription moves to once its term ends.
	NextTariff *NextTariffView `json:"next_tariff" doc:"Следующий тариф: включится сам, когда кончится срок; null — нет"`
	// CustomFields are the values of the admin's own fields (customfields.go).
	CustomFields map[string]string `json:"custom_fields" doc:"Свои поля админа (GET /api/v1/custom-fields) по ключу; поля без значения нет в объекте"`
	CreatedAt    time.Time         `json:"created_at"`
}

// userEnv is what every user of one response shares, read once for the whole response: a
// list of 500 users asked for the subscription address (six settings) and the online map
// (every slot of every node) 500 times each.
type userEnv struct {
	subBase string // "": no address yet, or the caller may not see links
	online  map[string]nodeapi.Online
	bans    map[int64]int64 // user → when the torrent ban ends; nil while the blocker is off
	// The lifecycle of the answer's users (lifecycleOf): whose term waits for its first
	// connection, and who has a next tariff.
	waiting map[int64]bool
	next    map[int64]domain.NextTariff
	fields  map[int64]map[string]string // the admin's own fields the caller sees, by user (fieldsOf)
	boosts  map[int64]db.UserBoost
	// members is the group of its own of each of the answer's users that has one (groupsOf),
	// tariffGroups the group of every tariff that has one: a user without a group of its own
	// is in its tariff's (domain.GroupOf).
	members      map[int64]int64
	tariffGroups map[int64]int64
	tariffFUP    map[int64]*domain.FUPConfig
	accounts     map[int64]string // the handle of each user's account for an addon (accountsOfUsers)
}

// groupsOf reads the groups of their own of the users of ids into e: one read for the whole
// answer.
func (h *handlers) groupsOf(ctx context.Context, e *userEnv, ids []int64) error {
	rows, err := h.d.Store.Q.ListUserGroupIDsOf(ctx, ids)
	if err != nil {
		return err
	}
	e.members = make(map[int64]int64, len(rows))
	for _, r := range rows {
		e.members[r.UserID] = r.GroupID
	}
	return nil
}

// groupOf is the group u is in: its own, or its tariff's.
func (e userEnv) groupOf(u db.User) int64 {
	tariff := int64(0)
	if u.TariffID.Valid {
		tariff = e.tariffGroups[u.TariffID.Int64]
	}
	return domain.GroupOf(e.members[u.ID], tariff)
}

// lifecycleOf reads the lifecycle of the users of ids into e: two small tables, one read
// each for the whole answer.
func (h *handlers) lifecycleOf(ctx context.Context, e *userEnv, ids []int64) error {
	var err error
	if e.waiting, err = domain.WaitingOf(ctx, h.d.Store.Q, ids); err != nil {
		return err
	}
	if e.next, err = domain.NextTariffsOf(ctx, h.d.Store.Q, ids); err != nil {
		return err
	}
	boostRows, err := h.d.Store.Q.ListUserBoostsOf(ctx, ids)
	if err != nil {
		return err
	}
	e.boosts = make(map[int64]db.UserBoost, len(boostRows))
	for _, b := range boostRows {
		e.boosts[b.UserID] = b
	}
	return nil
}

// linkBase is where the subscription links of the answer start: "" when the panel has no
// address yet, or when the caller may not see links. A link is the user's credential: a
// read-only key does not get it, nor does a support operator the admin did not let see the
// subscribers.
func (h *handlers) linkBase(ctx context.Context) string {
	if h.d.SubBase == nil || hidesLinks(ctx) {
		return ""
	}
	return h.d.SubBase(ctx)
}

// subLink is the subscription link of token under base (linkBase); "" without a base.
func subLink(base, token string) string {
	if base == "" {
		return ""
	}
	return base + "/" + token
}

func (h *handlers) userEnv(ctx context.Context) (userEnv, error) {
	e := userEnv{subBase: h.linkBase(ctx)}
	e.online = h.online()
	// Without them every user shows only the group of its own.
	if g, err := domain.TariffGroupIDs(ctx, h.d.Store.Q); err == nil {
		e.tariffGroups = g
	}
	spRows, err := h.d.Store.Q.ListTariffSpeedPolicies(ctx)
	if err != nil {
		return e, err
	}
	e.tariffFUP = make(map[int64]*domain.FUPConfig, len(spRows))
	for _, r := range spRows {
		if cfg := domain.DecodeFUP(r.Fup); cfg != nil {
			e.tariffFUP[r.ID] = cfg
		}
	}
	// The list still shows without them: a ban is a note on a user, not the user.
	if h.d.Settings == nil {
		return e, nil
	}
	if c, err := torrent.Load(ctx, h.d.Settings); err == nil && c.Enabled {
		if rows, err := h.d.Store.Q.ActiveTorrentBans(ctx, h.d.Now().Unix()); err == nil {
			e.bans = make(map[int64]int64, len(rows))
			for _, r := range rows {
				e.bans[r.UserID] = r.BannedUntil
			}
		}
	}
	return e, nil
}

// online is who is online by slot name: nobody when the panel runs without nodes.
func (h *handlers) online() map[string]nodeapi.Online {
	if h.d.Online == nil {
		return nil
	}
	return h.d.Online()
}

func (h *handlers) viewUser(u db.User, slots []string, bound int64, grants domain.GrantsLeft, env userEnv) UserView {
	now := h.d.Now()
	v := UserView{
		ID: u.ID, Name: u.Name, Account: env.accounts[u.ID], Contact: u.Contact, Note: u.Note, Tags: model.DecodeTags(u.Tags),
		State: domain.State(u, grants.Main(u.ID), now), TariffID: store.Int64Ptr(u.TariffID),
		TrafficLimit: store.Int64Ptr(u.TrafficLimit), TrafficExtra: grants.Main(u.ID), UsedUp: u.UsedUp, UsedDown: u.UsedDown,
		TotalUp: u.TotalUp, TotalDown: u.TotalDown, DeviceLimit: store.Int64Ptr(u.DeviceLimit), DeviceMode: u.DeviceMode,
		IPLimit: store.Int64Ptr(u.IpLimit), SpeedLimit: store.Int64Ptr(u.SpeedLimit),
		FUP: domain.DecodeUserFUP(u.Fup), Boost: domain.DecodeUserBoost(u.Boost),
		SpeedState: h.viewSpeedState(u, env, now), ResetStrategy: u.ResetStrategy, ExpiresAt: store.TimePtr(u.ExpiresAt),
		BillingDay: store.Int64Ptr(u.BillingDay),
		Inbounds:   domain.DecodeInbounds(u.Inbounds), OnlineAt: store.TimePtr(u.OnlineAt),
		CreatedAt: store.Time(u.CreatedAt), OnlineIPs: []string{}, BoundDevices: bound,
		Source: u.Source, FolderID: store.Int64Ptr(u.FolderID), Hidden: u.Hidden != 0,
	}
	if v.Inbounds == nil {
		v.Inbounds = []int64{}
	}
	if t, ok := domain.NextReset(u, now); ok {
		v.ResetsAt = &t
	}
	v.SubURL = subLink(env.subBase, u.SubToken)
	if until, ok := env.bans[u.ID]; ok {
		v.TorrentBan = store.TimePtr(sql.NullInt64{Int64: until, Valid: true})
	}
	v.OnlineIPs = env.liveIPs(slots)
	v.Online = len(v.OnlineIPs) > 0
	v.StartsOnConnect = env.waiting[u.ID]
	n, ok := env.next[u.ID]
	v.NextTariff = nextView(n, ok)
	v.CustomFields = fieldsOrEmpty(env.fields[u.ID])
	if g, ok := env.members[u.ID]; ok {
		v.GroupID = &g
	}
	if g := env.groupOf(u); g != 0 {
		v.EffectiveGroupID = &g
	}
	return v
}

// liveIPs merges the online devices of a user's slots: the own one and bound devices'.
func (e userEnv) liveIPs(slots []string) []string {
	out := []string{}
	for _, s := range slots {
		for _, ip := range e.online[s].IPs {
			if !slices.Contains(out, ip) {
				out = append(out, ip)
			}
		}
	}
	slices.Sort(out)
	return out
}

// userSlots maps the users of ids to the names of all their slots: for a list's page.
func (h *handlers) userSlots(ctx context.Context, ids []int64) (map[int64][]string, error) {
	rows, err := h.d.Store.Q.UserSlotsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	m := map[int64][]string{}
	for _, r := range rows {
		m[r.UserID] = append(m[r.UserID], r.SlotName)
	}
	return m, nil
}

type userOutput struct{ Body UserView }

type userIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

func (h *handlers) registerUsers() {
	tags := []string{"users"}
	huma.Register(h.api, huma.Operation{OperationID: "list-users", Method: http.MethodGet, Path: "/api/v1/users", Summary: "Список пользователей", Tags: tags}, h.listUsers)
	huma.Register(h.api, huma.Operation{OperationID: "create-user", Method: http.MethodPost, Path: "/api/v1/users", Summary: "Создать пользователя по тарифу", Tags: tags, DefaultStatus: http.StatusCreated}, h.createUser)
	huma.Register(h.api, huma.Operation{OperationID: "get-user", Method: http.MethodGet, Path: "/api/v1/users/{id}", Summary: "Пользователь", Tags: tags}, h.getUser)
	huma.Register(h.api, huma.Operation{OperationID: "update-user", Method: http.MethodPatch, Path: "/api/v1/users/{id}", Summary: "Изменить пользователя", Tags: tags}, h.updateUser)
	huma.Register(h.api, huma.Operation{OperationID: "delete-user", Method: http.MethodDelete, Path: "/api/v1/users/{id}", Summary: "Удалить пользователя", Tags: tags, DefaultStatus: http.StatusNoContent}, h.deleteUser)
	huma.Register(h.api, huma.Operation{OperationID: "extend-user", Method: http.MethodPost, Path: "/api/v1/users/{id}/extend", Summary: "Продлить", Tags: tags}, h.extendUser)
	huma.Register(h.api, huma.Operation{OperationID: "reset-user-traffic", Method: http.MethodPost, Path: "/api/v1/users/{id}/reset-traffic", Summary: "Сбросить трафик", Tags: tags}, h.resetUserTraffic)
	huma.Register(h.api, huma.Operation{OperationID: "reissue-user", Method: http.MethodPost, Path: "/api/v1/users/{id}/reissue", Summary: "Перевыпустить ссылку", Tags: tags}, h.reissueUser)
	huma.Register(h.api, huma.Operation{OperationID: "bulk-users", Method: http.MethodPost, Path: "/api/v1/users/bulk", Summary: "Массовое действие", Tags: tags}, h.bulkUsers)
	huma.Register(h.api, huma.Operation{OperationID: "bulk-users-preview", Method: http.MethodPost, Path: "/api/v1/users/bulk/preview",
		Summary: "Что сделает массовое действие: без изменений, для подтверждения", Tags: tags}, h.bulkPreview)
	huma.Register(h.api, huma.Operation{OperationID: "user-traffic", Method: http.MethodGet, Path: "/api/v1/users/{id}/traffic", Summary: "График трафика пользователя", Tags: tags}, h.userTraffic)
	huma.Register(h.api, huma.Operation{OperationID: "user-devices", Method: http.MethodGet, Path: "/api/v1/users/{id}/devices", Summary: "Адреса, с которых заходил пользователь", Tags: tags}, h.userDevices)
	huma.Register(h.api, huma.Operation{OperationID: "user-bound-devices", Method: http.MethodGet, Path: "/api/v1/users/{id}/bound-devices", Summary: "Устройства, привязанные к подписке", Tags: tags}, h.boundDevices)
	huma.Register(h.api, huma.Operation{OperationID: "unbind-device", Method: http.MethodDelete, Path: "/api/v1/users/{id}/bound-devices/{device}", Summary: "Отвязать устройство: его ключи сгорают", Tags: tags, DefaultStatus: http.StatusNoContent}, h.unbindDevice)
	huma.Register(h.api, huma.Operation{OperationID: "rename-device", Method: http.MethodPatch, Path: "/api/v1/users/{id}/bound-devices/{device}", Summary: "Переименовать привязанное устройство", Tags: tags}, h.renameDevice)
	huma.Register(h.api, huma.Operation{OperationID: "ban-device", Method: http.MethodPost, Path: "/api/v1/users/{id}/bound-devices/{device}/ban", Summary: "Заблокировать устройство: отвязать и не давать привязаться снова по его ID", Tags: tags, DefaultStatus: http.StatusCreated}, h.banDevice)
	huma.Register(h.api, huma.Operation{OperationID: "device-bans", Method: http.MethodGet, Path: "/api/v1/users/{id}/device-bans", Summary: "Заблокированные устройства пользователя", Tags: tags}, h.deviceBans)
	huma.Register(h.api, huma.Operation{OperationID: "unban-device", Method: http.MethodDelete, Path: "/api/v1/users/{id}/device-bans/{ban}", Summary: "Разблокировать устройство: оно снова сможет привязаться", Tags: tags, DefaultStatus: http.StatusNoContent}, h.unbanDevice)
	h.registerUserOnline(tags)
	h.registerUserBoost(tags)
	h.registerLifecycle()
}

func mapDomainErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, domain.ErrNoSlots):
		return huma.Error503ServiceUnavailable("no_free_slots")
	case errors.Is(err, domain.ErrBadBillingDay):
		return fieldErr("body.billing_day", "bad_billing_day")
	case errors.Is(err, domain.ErrBadSpeedLimit):
		return fieldErr("body.speed_limit", "bad_speed_limit")
	case errors.Is(err, domain.ErrBadIPLimit):
		return fieldErr("body.ip_limit", "bad_ip_limit")
	case errors.Is(err, domain.ErrBanShared):
		return refusal("device_no_hwid")
	}
	if fe, ok := fieldFromDomain(err); ok {
		return fe
	}
	return addonGrantRefusal(err)
}

// fieldFromDomain is the API's 422 of a field the domain refused (domain.FieldError), at
// body.<field>; ok false for any other error.
func fieldFromDomain(err error) (error, bool) {
	var fe *domain.FieldError
	if errors.As(err, &fe) {
		return fieldErr("body."+fe.Field, fe.Code), true
	}
	return nil, false
}

func (h *handlers) userResult(ctx context.Context, u db.User, err error) (*userOutput, error) {
	if err != nil {
		return nil, mapDomainErr(err)
	}
	slots, err := h.d.Store.Q.ListUserSlots(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	bound, err := h.d.Store.Q.CountBoundDevices(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	grants, err := domain.UserGrantsLeft(ctx, h.d.Store.Q, u.ID, h.d.Now())
	if err != nil {
		return nil, err
	}
	env, err := h.userEnv(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.lifecycleOf(ctx, &env, []int64{u.ID}); err != nil {
		return nil, err
	}
	if err := h.groupsOf(ctx, &env, []int64{u.ID}); err != nil {
		return nil, err
	}
	if env.fields, err = h.fieldsOf(ctx, u.ID); err != nil {
		return nil, err
	}
	if env.accounts, err = h.accountsOfUsers(ctx, []int64{u.ID}); err != nil {
		return nil, err
	}
	return &userOutput{Body: h.viewUser(u, slots, bound, grants, env)}, nil
}

// requireUser is nil when the user exists and a 404 not_found when it does not: the check
// the per-user endpoints (pools, grants, torrent bans) make before they touch anything.
func requireUser(ctx context.Context, q *db.Queries, id int64) error {
	if _, err := q.GetUser(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return huma.Error404NotFound("not_found")
	} else if err != nil {
		return err
	}
	return nil
}
