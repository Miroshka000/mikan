package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/torrent"
)

// TelegramLink is the Telegram account that manages a subscription in the bot.
type TelegramLink struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

type UserView struct {
	Telegram      *TelegramLink `json:"telegram,omitempty" doc:"Только в карточке пользователя"`
	Legacy        *LegacyLinks  `json:"legacy,omitempty" doc:"Старые ссылки подписки из панели, откуда импортирован пользователь. Только в карточке и не для ключа только на чтение: это тоже ссылка"`
	ID            int64         `json:"id"`
	Name          string        `json:"name"`
	Contact       string        `json:"contact"`
	Note          string        `json:"note"`
	Tags          []string      `json:"tags"`
	State         string        `json:"state" enum:"active,expiring,limited,expired,disabled"`
	TariffID      *int64        `json:"tariff_id"`
	TrafficLimit  *int64        `json:"traffic_limit" doc:"Байты за период; null — без лимита"`
	TrafficExtra  int64         `json:"traffic_extra" doc:"Байты, оставшиеся в пакетах трафика основного лимита: тратятся после лимита тарифа"`
	UsedUp        int64         `json:"used_up"`
	UsedDown      int64         `json:"used_down"`
	TotalUp       int64         `json:"total_up"`
	TotalDown     int64         `json:"total_down"`
	DeviceLimit   *int64        `json:"device_limit"`
	DeviceMode    string        `json:"device_mode" enum:"bound,online" doc:"Как считается лимит устройств: bound: привязанные устройства, online: любое число устройств, считаются только одновременно онлайн"`
	SpeedLimit    *int64        `json:"speed_limit" doc:"Мбит/с в каждую сторону; null — без ограничения"`
	ResetStrategy string        `json:"reset_strategy" enum:"none,month_start,period" doc:"month_start — раз в месяц: в день оплаты, без него 1-го числа"`
	ResetsAt      *time.Time    `json:"resets_at"`
	ExpiresAt     *time.Time    `json:"expires_at"`
	BillingDay    *int64        `json:"billing_day" doc:"День месяца, в который заканчивается срок (1–31); null — продление днями"`
	Inbounds      []int64       `json:"inbounds" doc:"Разрешённые подключения; пусто — все"`
	SubURL        string        `json:"sub_url"`
	Online        bool          `json:"online"`
	OnlineIPs     []string      `json:"online_ips"`
	BoundDevices  int64         `json:"bound_devices" doc:"Привязанные устройства: с привязкой это занятые места"`
	OnlineAt      *time.Time    `json:"online_at"`
	TorrentBan    *time.Time    `json:"torrent_ban" doc:"До какого времени действует бан блокировщика торрентов; null — бана нет"`
	Source        string        `json:"source" enum:"admin,bot,web,trial,free,import" doc:"Откуда пользователь: admin — создан в панели или по ключу API, bot — куплен в боте, web — куплен на сайте, trial — пробный период бота, free — бесплатный тариф из бота или Mini App, import — перенесён из другой панели. Заполняется при создании, не меняется"`
	FolderID      *int64        `json:"folder_id" doc:"Папка пользователя; null — вне папок"`
	GroupID       *int64        `json:"group_id" doc:"Своя группа клиента, заданная в карточке; null — группа его тарифа"`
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
	fields  map[int64]map[string]string // the admin's own fields, by user
	// members is the group of its own of each of the answer's users that has one (groupsOf),
	// tariffGroups the group of every tariff that has one: a user without a group of its own
	// is in its tariff's (domain.GroupOf).
	members      map[int64]int64
	tariffGroups map[int64]int64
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
	e.fields, err = userFields(ctx, h.d.Store.Q, ids)
	return err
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

func (h *handlers) userEnv(ctx context.Context) userEnv {
	e := userEnv{subBase: h.linkBase(ctx)}
	e.online = h.online()
	// Without them every user shows only the group of its own.
	if g, err := domain.TariffGroupIDs(ctx, h.d.Store.Q); err == nil {
		e.tariffGroups = g
	}
	// The list still shows without them: a ban is a note on a user, not the user.
	if h.d.Settings == nil {
		return e
	}
	if c, err := torrent.Load(ctx, h.d.Settings); err == nil && c.Enabled {
		if rows, err := h.d.Store.Q.ActiveTorrentBans(ctx, h.d.Now().Unix()); err == nil {
			e.bans = make(map[int64]int64, len(rows))
			for _, r := range rows {
				e.bans[r.UserID] = r.BannedUntil
			}
		}
	}
	return e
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
		ID: u.ID, Name: u.Name, Contact: u.Contact, Note: u.Note, Tags: domain.DecodeTags(u.Tags),
		State: domain.State(u, grants.Main(u.ID), now), TariffID: store.Int64Ptr(u.TariffID),
		TrafficLimit: store.Int64Ptr(u.TrafficLimit), TrafficExtra: grants.Main(u.ID), UsedUp: u.UsedUp, UsedDown: u.UsedDown,
		TotalUp: u.TotalUp, TotalDown: u.TotalDown, DeviceLimit: store.Int64Ptr(u.DeviceLimit), DeviceMode: u.DeviceMode,
		SpeedLimit: store.Int64Ptr(u.SpeedLimit), ResetStrategy: u.ResetStrategy, ExpiresAt: store.TimePtr(u.ExpiresAt),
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

type listUsersInput struct {
	State  string `query:"state" enum:"all,active,expiring,limited,expired,disabled,attention" default:"all" doc:"attention — исчерпан лимит, истекают и истекли, в этом порядке: одним запросом для обзора"`
	Query  string `query:"q" maxLength:"100" doc:"Поиск по имени, контакту, заметке и меткам. Оператору поддержки без показа подписчиков закрыт: 403 support_denied"`
	Folder string `query:"folder" maxLength:"20" default:"all" doc:"all — любая; none — вне папок; число — id папки"`
	Group  string `query:"group" maxLength:"20" default:"all" doc:"all — любая; none — ни в какой группе; число — id группы. Группа клиента — своя или его тарифа (effective_group_id)"`
	Source string `query:"source" enum:"all,admin,bot,web,trial,free,import" default:"all" doc:"Откуда пользователь, см. source у пользователя"`
	Hidden string `query:"hidden" enum:"hide,show,only" default:"show" doc:"show — вместе со скрытыми (по умолчанию: скрытие касается только списка в панели); hide — без скрытых; only — только скрытые"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	Offset int    `query:"offset" minimum:"0" default:"0"`
}

type UserCounts struct {
	All      int `json:"all"`
	Active   int `json:"active"`
	Expiring int `json:"expiring"`
	Limited  int `json:"limited"`
	Expired  int `json:"expired"`
	Disabled int `json:"disabled"`
}

type listUsersOutput struct {
	Body struct {
		Items  []UserView `json:"items"`
		Total  int        `json:"total" doc:"Сколько подходит под фильтр"`
		Counts UserCounts `json:"counts" doc:"Пользователи по состояниям среди подходящих под папку, группу, источник и скрытых; состояние и поиск не учитываются. Только на первой странице (offset = 0), на следующих — нули"`
		// Each facet is counted with the other filters applied and its own left out, so a
		// chip says how many users it would show.
		FolderCounts map[string]int `json:"folder_counts" doc:"Пользователи по папкам (ключ — id папки, none — вне папок) среди подходящих под группу, источник и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		GroupCounts  map[string]int `json:"group_counts" doc:"Пользователи по группам (ключ — id группы, none — ни в какой) среди подходящих под папку, источник и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		SourceCounts map[string]int `json:"source_counts" doc:"Пользователи по источникам (admin, bot, web, trial, free, import) среди подходящих под папку, группу и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		UsersTotal   int            `json:"users_total" doc:"Все пользователи панели, как бы ни был задан фильтр. Только на первой странице (offset = 0), на следующих — 0"`
		HiddenTotal  int            `json:"hidden_total" doc:"Сколько из них скрыто. Только на первой странице (offset = 0), на следующих — 0"`
	}
}

type userOutput struct{ Body UserView }

type userIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

// reissueUserInput: the body is optional, a request without one reissues as before.
type reissueUserInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body *struct {
		NotifyTelegram bool `json:"notify_telegram,omitempty" doc:"Прислать клиенту новую ссылку в Telegram, если к подписке привязан аккаунт; что вышло, скажут telegram_notified и telegram_error. Оператору поддержки, которому не открыты подписчики, недоступно (403 support_denied)"`
	}
}

// ReissueResult is the user with the new link, and how the message about it to the client
// went: only when the request asked for one.
type ReissueResult struct {
	UserView
	TelegramNotified bool   `json:"telegram_notified,omitempty" doc:"Только с notify_telegram: Telegram принял сообщение с новой ссылкой"`
	TelegramError    string `json:"telegram_error,omitempty" enum:"tg_not_linked,bot_off,tg_blocked,tg_send_failed" doc:"Только с notify_telegram, когда сообщение не ушло. tg_not_linked: к подписке не привязан Telegram; bot_off: бот выключен или не запущен; tg_blocked: Telegram отказал насовсем (клиент заблокировал бота или удалил аккаунт); tg_send_failed: другая ошибка или Telegram не ответил вовремя (тогда сообщение может прийти позже). Ссылка перевыпущена в любом случае"`
}

type reissueOutput struct{ Body ReissueResult }

type createUserInput struct {
	Body struct {
		Name    string `json:"name" minLength:"1" maxLength:"100"`
		Contact string `json:"contact,omitempty" maxLength:"100"`
		// What the client gets over its tariff: a template of clients fills it in the form.
		ClientSpecBody
		TemplateID int64 `json:"template_id,omitempty" minimum:"1" doc:"Шаблон клиентов, из которого взяты значения: только для журнала"`
		// CustomFields are values of the admin's own fields, by key.
		CustomFields map[string]string `json:"custom_fields,omitempty" maxProperties:"30" doc:"Значения своих полей по ключу; пустая строка — без значения"`
	}
}

type patchUserInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name             *string           `json:"name,omitempty" minLength:"1" maxLength:"100"`
		Contact          *string           `json:"contact,omitempty" maxLength:"100"`
		Note             *string           `json:"note,omitempty" maxLength:"2000"`
		Tags             *[]string         `json:"tags,omitempty" maxItems:"20"`
		Disabled         *bool             `json:"disabled,omitempty"`
		TrafficLimit     *int64            `json:"traffic_limit,omitempty" minimum:"0"`
		TrafficUnlimited bool              `json:"traffic_unlimited,omitempty"`
		DeviceLimit      *int64            `json:"device_limit,omitempty" minimum:"1" maximum:"100"`
		DevicesUnlimited bool              `json:"devices_unlimited,omitempty"`
		DeviceMode       *string           `json:"device_mode,omitempty" enum:"bound,online" doc:"Как считается лимит устройств: bound: привязанные устройства, online: любое число, считаются только одновременно онлайн"`
		SpeedLimit       *int64            `json:"speed_limit,omitempty" minimum:"1" maximum:"100000" doc:"Скорость, Мбит/с в каждую сторону"`
		SpeedUnlimited   bool              `json:"speed_unlimited,omitempty" doc:"Снять ограничение скорости"`
		ResetStrategy    *string           `json:"reset_strategy,omitempty" enum:"none,month_start,period" doc:"Когда обнулять трафик этому клиенту: основной и групп со своим лимитом. Продление, смена тарифа и применение тарифа к выданным подпискам снова ставят сброс тарифа; с tariff_id в том же запросе действует этот. Начавшийся период остаётся: если по новому правилу он уже прошёл, трафик обнулится при ближайшей проверке"`
		ExpiresAt        *time.Time        `json:"expires_at,omitempty"`
		NeverExpires     bool              `json:"never_expires,omitempty"`
		BillingDay       *int64            `json:"billing_day,omitempty" minimum:"0" maximum:"31" doc:"День оплаты 1–31; 0 — убрать"`
		Inbounds         *[]int64          `json:"inbounds,omitempty"`
		TariffID         *int64            `json:"tariff_id,omitempty" minimum:"1" doc:"Применить тариф: лимиты из тарифа, срок — от сегодня"`
		Hidden           *bool             `json:"hidden,omitempty" doc:"Скрыть пользователя из списка или вернуть в него; доступ он не теряет"`
		FolderID         *int64            `json:"folder_id,omitempty" minimum:"0" doc:"Положить в папку; 0 — убрать из папки"`
		GroupID          *int64            `json:"group_id,omitempty" minimum:"0" doc:"Своя группа клиента: от неё зависят серверы и адреса, которые он видит; 0 — убрать свою, клиент вернётся в группу тарифа"`
		CustomFields     map[string]string `json:"custom_fields,omitempty" maxProperties:"30" doc:"Значения своих полей по ключу, только названные; пустая строка стирает значение"`
		StartsOnConnect  *bool             `json:"starts_on_connect,omitempty" doc:"true — срок ждёт первого подключения (только у не подключавшегося, со сроком впереди: иначе 422 already_connected, no_term_end, term_ended); false — запустить ждущий срок сейчас. Дата окончания, заданная вручную (expires_at, never_expires), тоже запускает его и остаётся как задана"`
	}
}

type extendInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Days   int64 `json:"days,omitempty" minimum:"0" maximum:"3650"`
		Months int   `json:"months,omitempty" minimum:"0" maximum:"36" doc:"Месяцами: до дня оплаты или того же числа"`
	}
}

type bulkInput struct {
	Body struct {
		IDs    []int64     `json:"ids,omitempty" maxItems:"1000" doc:"Пользователи по id; задаётся либо ids, либо filter"`
		Filter *BulkFilter `json:"filter,omitempty" doc:"Все, кто подходит под фильтр списка пользователей (те же параметры и тот же смысл, что у GET /users), сколько бы их ни было; задаётся либо ids, либо filter"`
		Expect string      `json:"expect,omitempty" pattern:"^[0-9a-f]{64}$" doc:"Только с filter, и для действия обязательно: digest из предпросмотра с тем же filter. Если под фильтр сейчас подходят не ровно те же пользователи (другое число или хоть один другой) — 409 filter_changed, и ничего не сделано. Предпросмотр его значение не проверяет"`
		Action string      `json:"action" enum:"extend,reset,disable,enable,delete,hide,unhide,move,group" doc:"hide и unhide прячут пользователей из списка и возвращают, move кладёт в папку: ни то ни другое не меняет доступ. group даёт клиентам свою группу: от неё зависят серверы и адреса, которые они видят"`
		Days   int64       `json:"days,omitempty" minimum:"0" maximum:"3650" doc:"Для extend; не задано — на один период: до следующего дня оплаты или на 30 дней"`
		Folder int64       `json:"folder_id,omitempty" minimum:"0" doc:"Для move: папка; 0 или не задано — убрать из папок"`
		Group  int64       `json:"group_id,omitempty" minimum:"0" doc:"Для group: группа; 0 или не задано — убрать свою группу, клиенты вернутся в группы своих тарифов"`
	}
}

// BulkFilter is the users list's filter (listUsersInput without the page) in a bulk body.
type BulkFilter struct {
	State  string `json:"state,omitempty" enum:"all,active,expiring,limited,expired,disabled,attention" default:"all"`
	Query  string `json:"q,omitempty" maxLength:"100" doc:"Оператору поддержки без показа подписчиков закрыт: 403 support_denied"`
	Folder string `json:"folder,omitempty" maxLength:"20" default:"all" doc:"all — любая; none — вне папок; число — id папки"`
	Group  string `json:"group,omitempty" maxLength:"20" default:"all" doc:"all — любая; none — ни в какой группе; число — id группы (своей или тарифа)"`
	Source string `json:"source,omitempty" enum:"all,admin,bot,web,trial,free,import" default:"all"`
	Hidden string `json:"hidden,omitempty" enum:"hide,show,only" default:"show" doc:"Как у списка: по умолчанию вместе со скрытыми"`
}

type bulkOutput struct {
	Body struct {
		Affected int `json:"affected"`
	}
}

// BulkSample is one of the users a bulk action would change, as it is and what changes.
type BulkSample struct {
	UserID       int64      `json:"user_id"`
	UserName     string     `json:"user_name"`
	State        string     `json:"state" enum:"active,expiring,limited,expired,disabled"`
	ExpiresAt    *time.Time `json:"expires_at"`
	ExpiresAfter *time.Time `json:"expires_after,omitempty" doc:"extend: новый конец срока"`
	Used         int64      `json:"used" doc:"Израсходовано за период: reset начинает период заново"`
	FolderID     *int64     `json:"folder_id"`
	GroupID      *int64     `json:"group_id" doc:"Только для group: своя группа клиента сейчас"`
}

// BulkAtStake is what the users a deletion reaches hold, as the removal of the inactive
// counts it: what a deletion takes with them.
type BulkAtStake struct {
	Active      int `json:"active" doc:"Ещё работают: срок и трафик не кончились, не отключены"`
	WithBalance int `json:"with_balance" doc:"С деньгами на балансе привязанного аккаунта"`
	Paying      int `json:"paying" doc:"С платежом, который ещё не применён, или пополнением на проверке"`
	Granted     int `json:"granted" doc:"С действующими пакетами трафика"`
}

type bulkPreviewOutput struct {
	Body struct {
		Requested int          `json:"requested" doc:"Сколько разных пользователей в запросе"`
		Found     int          `json:"found" doc:"Сколько из них есть: к ним действие и применится (affected)"`
		Missing   int          `json:"missing" doc:"Сколько уже удалены"`
		Changed   int          `json:"changed" doc:"Скольких действие изменит"`
		Unchanged int          `json:"unchanged" doc:"Сколько уже такие: например, уже отключены"`
		Sample    []BulkSample `json:"sample" doc:"Первые 10 изменяемых, по id"`
		AtStake   *BulkAtStake `json:"at_stake,omitempty" doc:"Только для delete: что удалится вместе с пользователями"`
		Digest    string       `json:"digest,omitempty" doc:"Только с filter: SHA-256 (hex) списка id подходящих пользователей по возрастанию через запятую; его передают в действие как expect"`
	}
}

type trafficInput struct {
	ID    int64  `path:"id" minimum:"1"`
	Range string `query:"range" enum:"24h,7d,30d" default:"7d"`
}

type TrafficPoint struct {
	T    time.Time `json:"t"`
	Up   int64     `json:"up"`
	Down int64     `json:"down"`
}

type trafficOutput struct {
	Body struct {
		Points []TrafficPoint `json:"points"`
	}
}

type DeviceView struct {
	IP        string    `json:"ip"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Online    bool      `json:"online"`
}

type devicesOutput struct{ Body []DeviceView }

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
	case errors.Is(err, domain.ErrBanShared):
		return refusal("device_no_hwid")
	}
	if fe, ok := fieldFromDomain(err); ok {
		return fe
	}
	return err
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

// folderFilter is the list's folder parameter: any folder, none, or one folder.
type folderFilter struct {
	any bool
	id  sql.NullInt64 // invalid: no folder
}

// parseFolderFilter reads s; a bad one is refused at location.
func parseFolderFilter(s, location string) (folderFilter, error) {
	switch s {
	case "", "all":
		return folderFilter{any: true}, nil
	case "none":
		return folderFilter{}, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return folderFilter{}, fieldErrValue(location, "bad_folder", s)
	}
	return folderFilter{id: sql.NullInt64{Int64: id, Valid: true}}, nil
}

// has tells whether f takes the folder (or the group) id, 0 being none.
func (f folderFilter) has(id int64) bool {
	return f.any || f.id == sql.NullInt64{Int64: id, Valid: id != 0}
}

// facetKey is the key of a folder or a group in folder_counts and group_counts, 0 being none.
func facetKey(id int64) string {
	if id == 0 {
		return "none"
	}
	return strconv.FormatInt(id, 10)
}

// stateAttention lists what the overview asks the admin to look at: users out of traffic,
// then those about to expire, then the expired; one request instead of three.
const stateAttention = "attention"

// userFilter is the users list's filter, and what a bulk action by filter takes its users
// by: the same query on both sides (ListUserIDsMatching), so "the users that match" are the
// same users. PostgreSQL does the matching: a page reads its own users, not all of them.
type userFilter struct {
	state, source, hidden string
	query                 string // lowercased and trimmed; empty: no search
	folder                folderFilter
	// group is the group a user is in (its own, or its tariff's), read as the folder is.
	group folderFilter
}

// userFilterIn is what newUserFilter reads, every field as the list's parameter of its name.
type userFilterIn struct {
	State, Query, Folder, Group, Source, Hidden string
}

// newUserFilter reads a filter whose fields are at at ("query." for the list, "body.filter."
// for a bulk body); what is not given is the list's default. A search by name, contact, note
// or tag tells with its total and the ids it finds whether the text is in a subscriber,
// however the answer is masked: an operator who may not see the subscribers does not search
// them.
func newUserFilter(ctx context.Context, at string, in userFilterIn) (userFilter, error) {
	f := userFilter{state: cmp.Or(in.State, "all"), source: cmp.Or(in.Source, "all"), hidden: cmp.Or(in.Hidden, "show"), query: strings.ToLower(strings.TrimSpace(in.Query))}
	if f.query != "" && hidesPeople(ctx) {
		return userFilter{}, huma.Error403Forbidden("support_denied")
	}
	var err error
	if f.folder, err = parseFolderFilter(in.Folder, at+"folder"); err != nil {
		return f, err
	}
	if f.group, err = parseFolderFilter(in.Group, at+"group"); err != nil {
		return f, fieldErrValue(at+"group", "bad_group", in.Group)
	}
	return f, nil
}

// states are the states f takes, nil for any: active takes the expiring too, attention its
// three.
func (f userFilter) states() []string {
	switch f.state {
	case "all":
		return nil
	case stateAttention:
		return []string{domain.StateLimited, domain.StateExpiring, domain.StateExpired}
	case domain.StateActive:
		return []string{domain.StateActive, domain.StateExpiring}
	}
	return []string{f.state}
}

// takesState tells whether f takes a user in state st.
func (f userFilter) takesState(st string) bool {
	s := f.states()
	return len(s) == 0 || slices.Contains(s, st)
}

// hiddenArg is f's hidden as the queries take it: NULL for any ("show"), else whether the
// user is hidden ("only"; "hide" takes the users that are not).
func (f userFilter) hiddenArg() sql.NullBool {
	if f.hidden == "show" {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: f.hidden == "only", Valid: true}
}

// takesHidden tells whether f takes a user that is hidden or not.
func (f userFilter) takesHidden(hidden bool) bool {
	h := f.hiddenArg()
	return !h.Valid || h.Bool == hidden
}

// sourceArg is f's source as the queries take it: NULL for any.
func (f userFilter) sourceArg() sql.NullString {
	if f.source == "all" {
		return sql.NullString{}
	}
	return sql.NullString{String: f.source, Valid: true}
}

// takesSource tells whether f takes a user from source.
func (f userFilter) takesSource(source string) bool {
	s := f.sourceArg()
	return !s.Valid || s.String == source
}

// matchArgs are CountUsersMatching's arguments: f at now.
func (f userFilter) matchArgs(now time.Time) db.CountUsersMatchingParams {
	return db.CountUsersMatchingParams{Now: now.Unix(), ExpiringWithin: domain.ExpiringWithin, Q: []byte(f.query),
		AnyFolder: f.folder.any, FolderID: f.folder.id, AnyGroup: f.group.any, GroupID: f.group.id,
		Source: f.sourceArg(), Hidden: f.hiddenArg(), States: f.states()}
}

// pageArgs are ListUserIDsMatching's: f at now, limit users from offset on.
func (f userFilter) pageArgs(now time.Time, limit, offset int) db.ListUserIDsMatchingParams {
	a := f.matchArgs(now)
	return db.ListUserIDsMatchingParams{Now: a.Now, ExpiringWithin: a.ExpiringWithin, Q: a.Q,
		AnyFolder: a.AnyFolder, FolderID: a.FolderID, AnyGroup: a.AnyGroup, GroupID: a.GroupID,
		Source: a.Source, Hidden: a.Hidden, States: a.States,
		Attention: f.state == stateAttention, Lim: int64(limit), Off: int64(offset)}
}

// matchingIDs are the ids of the users f matches now, up to limit of them: the users the
// list shows for it.
func (h *handlers) matchingIDs(ctx context.Context, f userFilter, limit int) ([]int64, error) {
	return h.d.Store.Q.ListUserIDsMatching(ctx, f.pageArgs(h.d.Now(), limit, 0))
}

// userFacets are the counts of the list's first page (listUsersOutput says what each counts).
type userFacets struct {
	counts                   UserCounts
	folders, groups, sources map[string]int
	users, hidden            int
	// matched is how many users f matches whole, but for its search, which is not counted by.
	matched int
}

// facets counts the users by f from one read of how many there are of each kind
// (CountUserFacets).
func (h *handlers) facets(ctx context.Context, f userFilter, now time.Time) (userFacets, error) {
	c := userFacets{folders: map[string]int{"none": 0}, groups: map[string]int{"none": 0}, sources: map[string]int{}}
	for _, o := range domain.UserOrigins {
		c.sources[o] = 0
	}
	folders, err := h.d.Store.Q.ListFolders(ctx)
	if err != nil {
		return c, err
	}
	for _, fo := range folders {
		c.folders[facetKey(fo.ID)] = 0
	}
	groups, err := h.d.Store.Q.ListGroups(ctx)
	if err != nil {
		return c, err
	}
	for _, g := range groups {
		c.groups[facetKey(g.ID)] = 0
	}
	kinds, err := h.d.Store.Q.CountUserFacets(ctx, db.CountUserFacetsParams{Now: now.Unix(), ExpiringWithin: domain.ExpiringWithin})
	if err != nil {
		return c, err
	}
	for _, k := range kinds {
		c.add(f, k)
	}
	return c, nil
}

// add counts the users of kind k into c: each count with the other parts of f and without
// its own, the states without the state and the search.
func (c *userFacets) add(f userFilter, k db.CountUserFacetsRow) {
	n := int(k.N)
	c.users += n
	if k.Hidden {
		c.hidden += n
	}
	okHidden, okFolder, okGroup, okSource := f.takesHidden(k.Hidden), f.folder.has(k.FolderID), f.group.has(k.GroupID), f.takesSource(k.Source)
	if okHidden && okGroup && okSource {
		c.folders[facetKey(k.FolderID)] += n
	}
	if okHidden && okFolder && okSource {
		c.groups[facetKey(k.GroupID)] += n
	}
	if okHidden && okFolder && okGroup {
		c.sources[k.Source] += n
	}
	if !okHidden || !okFolder || !okGroup || !okSource {
		return
	}
	c.counts.add(k.State, n)
	if f.takesState(k.State) {
		c.matched += n
	}
}

// add counts n users in state st: the expiring are active too.
func (c *UserCounts) add(st string, n int) {
	c.All += n
	switch st {
	case domain.StateActive:
		c.Active += n
	case domain.StateExpiring:
		c.Expiring += n
		c.Active += n
	case domain.StateLimited:
		c.Limited += n
	case domain.StateExpired:
		c.Expired += n
	case domain.StateDisabled:
		c.Disabled += n
	}
}

func (h *handlers) listUsers(ctx context.Context, in *listUsersInput) (*listUsersOutput, error) {
	f, err := newUserFilter(ctx, "query.", userFilterIn{State: in.State, Query: in.Query, Folder: in.Folder, Group: in.Group, Source: in.Source, Hidden: in.Hidden})
	if err != nil {
		return nil, err
	}
	now := h.d.Now()
	ids, err := h.d.Store.Q.ListUserIDsMatching(ctx, f.pageArgs(now, in.Limit, in.Offset))
	if err != nil {
		return nil, err
	}
	out := &listUsersOutput{}
	b := &out.Body
	// The counts are the first page's: the pages after it come as the admin scrolls, and each
	// would read every user again for the same numbers.
	var c *userFacets
	if in.Offset == 0 {
		fc, err := h.facets(ctx, f, now)
		if err != nil {
			return nil, err
		}
		c = &fc
		b.Counts, b.FolderCounts, b.GroupCounts, b.SourceCounts, b.UsersTotal, b.HiddenTotal = fc.counts, fc.folders, fc.groups, fc.sources, fc.users, fc.hidden
	} else {
		b.FolderCounts, b.GroupCounts, b.SourceCounts = map[string]int{}, map[string]int{}, map[string]int{}
	}
	if b.Total, err = h.listTotal(ctx, f, now, in, len(ids), c); err != nil {
		return nil, err
	}
	if b.Items, err = h.pageViews(ctx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// listTotal is how many users f matches: a page short of its limit tells it, so do the first
// page's counts when there is no search (c); else they are counted.
func (h *handlers) listTotal(ctx context.Context, f userFilter, now time.Time, in *listUsersInput, page int, c *userFacets) (int, error) {
	switch {
	case page < in.Limit && (page > 0 || in.Offset == 0):
		return in.Offset + page, nil
	case c != nil && f.query == "":
		return c.matched, nil
	}
	n, err := h.d.Store.Q.CountUsersMatching(ctx, f.matchArgs(now))
	return int(n), err
}

// pageViews are the users of ids as the list shows them, in the order of ids; a user deleted
// since the ids were read is left out.
func (h *handlers) pageViews(ctx context.Context, ids []int64) ([]UserView, error) {
	views := make([]UserView, 0, len(ids))
	if len(ids) == 0 {
		return views, nil
	}
	users, err := h.d.Store.Q.ListUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	names, err := h.userSlots(ctx, ids)
	if err != nil {
		return nil, err
	}
	bound, err := h.boundOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	grants, err := domain.GrantsLeftOf(ctx, h.d.Store.Q, ids, h.d.Now())
	if err != nil {
		return nil, err
	}
	env := h.userEnv(ctx)
	if err := h.lifecycleOf(ctx, &env, ids); err != nil {
		return nil, err
	}
	if err := h.groupsOf(ctx, &env, ids); err != nil {
		return nil, err
	}
	byID := make(map[int64]db.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	for _, id := range ids {
		if u, ok := byID[id]; ok {
			views = append(views, h.viewUser(u, names[id], bound[id], grants, env))
		}
	}
	return views, nil
}

// boundOf is how many devices are bound to each of the users of ids.
func (h *handlers) boundOf(ctx context.Context, ids []int64) (map[int64]int64, error) {
	counts, err := h.d.Store.Q.CountBoundDevicesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	bound := make(map[int64]int64, len(counts))
	for _, c := range counts {
		bound[c.UserID] = c.N
	}
	return bound, nil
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
	env := h.userEnv(ctx)
	if err := h.lifecycleOf(ctx, &env, []int64{u.ID}); err != nil {
		return nil, err
	}
	if err := h.groupsOf(ctx, &env, []int64{u.ID}); err != nil {
		return nil, err
	}
	return &userOutput{Body: h.viewUser(u, slots, bound, grants, env)}, nil
}

func (h *handlers) createUser(ctx context.Context, in *createUserInput) (*userOutput, error) {
	fields, err := checkFieldValues(ctx, h.d.Store.Q, "user", in.Body.CustomFields)
	if err != nil {
		return nil, err
	}
	u, err := h.d.Users.CreateClient(ctx, in.Body.Name, in.Body.Contact, in.Body.spec())
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fieldErr("body.tariff_id", "tariff_not_found")
	}
	if err == nil {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.create", "user", strconv.FormatInt(u.ID, 10), byTemplate(map[string]any{"tariff_id": in.Body.TariffID}, in.Body.TemplateID))
		// The user is there already: a field deleted since the check is skipped (liveChanges).
		if len(fields) > 0 {
			err = h.d.Store.Tx(ctx, func(q *db.Queries) error { return setUserFields(ctx, q, u.ID, fields) })
		}
	}
	return h.userResult(ctx, u, err)
}

func (h *handlers) getUser(ctx context.Context, in *userIDInput) (*userOutput, error) {
	u, err := h.d.Users.Get(ctx, in.ID)
	out, err := h.userResult(ctx, u, err)
	if err == nil {
		if l, lerr := h.d.Store.Q.TgLinkOfUser(ctx, u.ID); lerr == nil {
			out.Body.Telegram = &TelegramLink{ID: l.TgID, Username: l.Username, Name: l.FirstName}
		}
		// An old link is a credential like the own one: not for a key that may only read.
		if !hidesLinks(ctx) {
			out.Body.Legacy = h.legacyLinks(ctx, u.ID)
		}
	}
	return out, err
}

func (h *handlers) updateUser(ctx context.Context, in *patchUserInput) (*userOutput, error) {
	b := in.Body
	if b.ExpiresAt != nil && (b.ExpiresAt.Year() < 0 || b.ExpiresAt.Year() > 9999) {
		return nil, fieldErr("body.expires_at", "bad_expiry")
	}
	p := domain.Patch{
		Name: b.Name, Contact: b.Contact, Note: b.Note, Tags: b.Tags, Disabled: b.Disabled,
		TrafficLimit: b.TrafficLimit, ClearTrafficLimit: b.TrafficUnlimited,
		DeviceLimit: b.DeviceLimit, ClearDeviceLimit: b.DevicesUnlimited, DeviceMode: b.DeviceMode,
		SpeedLimit: b.SpeedLimit, ClearSpeedLimit: b.SpeedUnlimited, ResetStrategy: b.ResetStrategy,
		ExpiresAt: b.ExpiresAt, ClearExpiry: b.NeverExpires, Inbounds: b.Inbounds, TariffID: b.TariffID, Hidden: b.Hidden,
		StartsOnConnect: b.StartsOnConnect,
	}
	if b.FolderID != nil {
		if *b.FolderID == 0 {
			p.ClearFolder = true
		} else {
			p.FolderID = b.FolderID
		}
	}
	if b.GroupID != nil {
		if *b.GroupID == 0 {
			p.ClearGroup = true
		} else {
			p.GroupID = b.GroupID
		}
	}
	if b.BillingDay != nil {
		if *b.BillingDay == 0 {
			p.ClearBillingDay = true
		} else {
			p.BillingDay = b.BillingDay
		}
	}
	// A rename is written down with the old name: the journal is where the admin finds who
	// a user was called before.
	var before string
	if b.Name != nil {
		if old, err := h.d.Users.Get(ctx, in.ID); err == nil {
			before = old.Name
		}
	}
	fields, err := checkFieldValues(ctx, h.d.Store.Q, "user", b.CustomFields)
	if err != nil {
		return nil, err
	}
	var u db.User
	// Only the own fields: nothing of the user's access changes, so nothing is told to the nodes.
	if p == (domain.Patch{}) && b.CustomFields != nil {
		u, err = h.d.Users.Get(ctx, in.ID)
	} else {
		u, err = h.d.Users.Update(ctx, in.ID, p)
	}
	if err == nil {
		var details map[string]any
		if b.Name != nil && u.Name != before {
			details = map[string]any{"name": u.Name, "name_was": before}
		}
		if len(b.CustomFields) > 0 {
			if details == nil {
				details = map[string]any{}
			}
			details["custom_fields"] = slices.Sorted(maps.Keys(b.CustomFields))
		}
		var d any // no details: nil, not an empty map
		if details != nil {
			d = details
		}
		h.audit(ctx, sessionOf(ctx).AdminID, "user.update", "user", strconv.FormatInt(in.ID, 10), d)
		if len(fields) > 0 {
			err = h.d.Store.Tx(ctx, func(q *db.Queries) error { return setUserFields(ctx, q, u.ID, fields) })
		}
	}
	return h.userResult(ctx, u, err)
}

func (h *handlers) deleteUser(ctx context.Context, in *userIDInput) (*struct{}, error) {
	if err := h.d.Users.Delete(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.delete", "user", strconv.FormatInt(in.ID, 10), nil)
	return nil, nil
}

func (h *handlers) extendUser(ctx context.Context, in *extendInput) (*userOutput, error) {
	b := in.Body
	if (b.Days > 0) == (b.Months > 0) {
		return nil, fieldErr("body", "extend_amount")
	}
	var u db.User
	var err error
	if b.Months > 0 {
		u, err = h.d.Users.ExtendMonths(ctx, in.ID, b.Months)
	} else {
		u, err = h.d.Users.Extend(ctx, in.ID, b.Days)
	}
	if err == nil {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.extend", "user", strconv.FormatInt(in.ID, 10), map[string]any{"days": b.Days, "months": b.Months})
	}
	return h.userResult(ctx, u, err)
}

// BoundDeviceView is a device bound to a subscription, as the admin sees it.
type BoundDeviceView struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name" doc:"Своё имя устройства от админа или подписчика; пусто — имя от приложения (модель, система)"`
	HWID        string    `json:"hwid" doc:"ID устройства от приложения; пусто — общее место приложений без ID"`
	OS          string    `json:"os"`
	OSVersion   string    `json:"os_version"`
	Model       string    `json:"model"`
	App         string    `json:"app"`
	LastIP      string    `json:"last_ip"`
	Online      bool      `json:"online"`
	CreatedAt   time.Time `json:"created_at"`
	LastSeen    time.Time `json:"last_seen"`
	TrafficUp   int64     `json:"traffic_up" doc:"Байты от устройства с тех пор, как оно привязано (до 0.5.0.5 не считались)"`
	TrafficDown int64     `json:"traffic_down" doc:"Байты к устройству с тех пор, как оно привязано"`
}

type boundDevicesOutput struct{ Body []BoundDeviceView }

type unbindInput struct {
	ID     int64 `path:"id" minimum:"1"`
	Device int64 `path:"device" minimum:"1"`
}

func (h *handlers) boundDevices(ctx context.Context, in *userIDInput) (*boundDevicesOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	devs, err := h.d.Store.Q.ListBoundDevices(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	rows, err := h.d.Store.Q.ListBoundDeviceSlots(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	name := make(map[int64]string, len(rows))
	for _, r := range rows {
		name[r.DeviceID] = r.SlotName
	}
	used, err := h.d.Store.Q.ListBoundDeviceTraffic(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	traffic := make(map[int64]db.ListBoundDeviceTrafficRow, len(used))
	for _, t := range used {
		traffic[t.DeviceID] = t
	}
	env := userEnv{online: h.online()}
	out := &boundDevicesOutput{Body: []BoundDeviceView{}}
	for _, d := range devs {
		out.Body = append(out.Body, BoundDeviceView{ID: d.ID, Name: d.Name, HWID: d.Hwid, OS: d.Os, OSVersion: d.OsVersion, Model: d.Model, App: d.App, LastIP: d.LastIp,
			Online: len(env.liveIPs([]string{name[d.ID]})) > 0, CreatedAt: store.Time(d.CreatedAt), LastSeen: store.Time(d.LastSeen),
			TrafficUp: traffic[d.ID].Up, TrafficDown: traffic[d.ID].Down})
	}
	return out, nil
}

func (h *handlers) unbindDevice(ctx context.Context, in *unbindInput) (*struct{}, error) {
	if err := h.d.Devices.Unbind(ctx, in.ID, in.Device, false); err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.unbind_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device})
	return nil, nil
}

type renameDeviceInput struct {
	ID     int64 `path:"id" minimum:"1"`
	Device int64 `path:"device" minimum:"1"`
	Body   struct {
		Name string `json:"name" maxLength:"40" doc:"Своё имя устройства, до 40 символов одной строкой; пустое — вернуть имя от приложения"`
	}
}

type renameDeviceOutput struct {
	Body struct {
		Name string `json:"name" doc:"Имя, как оно сохранено: без пробелов по краям"`
	}
}

func (h *handlers) renameDevice(ctx context.Context, in *renameDeviceInput) (*renameDeviceOutput, error) {
	name, err := h.d.Devices.Rename(ctx, in.ID, in.Device, in.Body.Name)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.rename_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device, "name": name})
	out := &renameDeviceOutput{}
	out.Body.Name = name
	return out, nil
}

// DeviceBanView is a device banned from a subscription.
type DeviceBanView struct {
	ID       int64     `json:"id"`
	HWID     string    `json:"hwid" doc:"ID устройства, которому закрыта привязка"`
	Label    string    `json:"label" doc:"Как устройство называлось, когда его заблокировали; пусто — приложение ничего о себе не сообщило"`
	Admin    string    `json:"admin" doc:"Кто заблокировал; пусто — ключ API или удалённый админ"`
	BannedAt time.Time `json:"banned_at"`
	// Until is set for a device the subscriber unbound: it may bind again from then.
	Until *time.Time `json:"until,omitempty" doc:"Подписчик сам отвязал устройство: оно сможет привязаться снова с этого момента; пусто — заблокировано админом навсегда"`
	// Forever: the subscriber unbound it, and it comes back only when the admin lets it.
	Forever bool `json:"forever,omitempty" doc:"Подписчик отвязал устройство, а вернуть его может только админ (until не показывается)"`
}

type deviceBanOutput struct{ Body DeviceBanView }

type deviceBansOutput struct{ Body []DeviceBanView }

type unbanInput struct {
	ID  int64 `path:"id" minimum:"1"`
	Ban int64 `path:"ban" minimum:"1"`
}

func (h *handlers) banDevice(ctx context.Context, in *unbindInput) (*deviceBanOutput, error) {
	admin := sessionOf(ctx).AdminID
	b, err := h.d.Devices.Ban(ctx, in.ID, in.Device, admin)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, admin, "user.ban_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device, "ban": b.ID, "label": b.Label})
	v := DeviceBanView{ID: b.ID, HWID: b.Hwid, Label: b.Label, BannedAt: store.Time(b.BannedAt)}
	if b.AdminID.Valid {
		if a, err := h.d.Store.Q.GetAdmin(ctx, b.AdminID.Int64); err == nil {
			v.Admin = a.Username
		}
	}
	return &deviceBanOutput{Body: v}, nil
}

func (h *handlers) deviceBans(ctx context.Context, in *userIDInput) (*deviceBansOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	rows, err := h.d.Store.Q.ListDeviceBans(ctx, db.ListDeviceBansParams{UserID: in.ID, Until: sql.NullInt64{Int64: h.d.Now().Unix(), Valid: true}})
	if err != nil {
		return nil, err
	}
	out := &deviceBansOutput{Body: make([]DeviceBanView, 0, len(rows))}
	for _, r := range rows {
		v := DeviceBanView{ID: r.ID, HWID: r.Hwid, Label: r.Label, Admin: r.AdminName, BannedAt: store.Time(r.BannedAt)}
		if r.Until.Valid {
			t := store.Time(r.Until.Int64)
			if domain.Forever(t) {
				v.Forever = true
			} else {
				v.Until = &t
			}
		}
		out.Body = append(out.Body, v)
	}
	return out, nil
}

func (h *handlers) unbanDevice(ctx context.Context, in *unbanInput) (*struct{}, error) {
	b, err := h.d.Devices.Unban(ctx, in.ID, in.Ban)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.unban_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"ban": b.ID, "label": b.Label})
	return nil, nil
}

func (h *handlers) resetUserTraffic(ctx context.Context, in *userIDInput) (*userOutput, error) {
	u, err := h.d.Users.ResetTraffic(ctx, in.ID)
	if err == nil {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.reset_traffic", "user", strconv.FormatInt(in.ID, 10), nil)
	}
	return h.userResult(ctx, u, err)
}

func (h *handlers) reissueUser(ctx context.Context, in *reissueUserInput) (*reissueOutput, error) {
	notify := in.Body != nil && in.Body.NotifyTelegram
	// The message goes to the subscriber's Telegram account, which an operator who may not see
	// the subscribers is not shown: whether it went would tell it whether there is one.
	if notify && hidesPeople(ctx) {
		return nil, huma.Error403Forbidden("support_denied")
	}
	u, err := h.d.Users.Reissue(ctx, in.ID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	// The new link stands whatever comes of the message: it goes after the reissue's
	// transaction, and the journal says how it went even if the admin left meanwhile.
	ctx = context.WithoutCancel(ctx)
	var res ReissueResult
	if notify {
		res.TelegramError = h.sendReissued(ctx, in.ID)
		res.TelegramNotified = res.TelegramError == ""
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.reissue", "user", strconv.FormatInt(in.ID, 10),
		map[string]any{"notify_telegram": notify, "telegram_notified": res.TelegramNotified})
	out, err := h.userResult(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	res.UserView = out.Body
	return &reissueOutput{Body: res}, nil
}

// sendReissued sends the client its new link in Telegram: "" when Telegram took the
// message, else the reason as telegram_error has it.
func (h *handlers) sendReissued(ctx context.Context, id int64) string {
	if h.d.Telegram == nil {
		return "bot_off"
	}
	err := h.d.Telegram.SendReissued(ctx, id)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, tgate.ErrOff):
		return "bot_off"
	case errors.Is(err, botpanel.ErrNotLinked):
		return "tg_not_linked"
	case errors.Is(err, botpanel.ErrBlocked):
		return "tg_blocked"
	}
	h.d.Log.Warn("telegram: the new link not sent", "user", id, "err", err)
	return "tg_send_failed"
}

// bulkOpt is what the action of in needs besides the users.
func bulkOpt(in *bulkInput) domain.BulkOpt {
	opt := domain.BulkOpt{Days: in.Body.Days}
	if in.Body.Action == domain.BulkMove && in.Body.Folder > 0 {
		opt.Folder = &in.Body.Folder
	}
	if in.Body.Action == domain.BulkGroup && in.Body.Group > 0 {
		opt.Group = &in.Body.Group
	}
	return opt
}

// maxBulkFilterUsers is how many users a bulk action by filter may reach: one transaction
// locks them all, and a filter that takes more is narrowed (a var for the tests).
var maxBulkFilterUsers = 20000

// bulkTargets are the users the body names: its ids, or the users its filter matches now
// (the list's own filter, so they are the users the list shows for it). One of the two;
// expect goes with a filter only.
func (h *handlers) bulkTargets(ctx context.Context, in *bulkInput) ([]int64, error) {
	b := &in.Body
	switch {
	case b.Filter != nil && len(b.IDs) > 0:
		return nil, fieldErr("body.filter", "ids_or_filter")
	case b.Filter == nil && len(b.IDs) == 0:
		return nil, fieldErr("body.ids", "ids_or_filter")
	case b.Filter == nil && b.Expect != "":
		return nil, fieldErr("body.expect", "expect_with_ids")
	case b.Filter == nil:
		return b.IDs, nil
	}
	f := b.Filter
	uf, err := newUserFilter(ctx, "body.filter.", userFilterIn{State: f.State, Query: f.Query, Folder: f.Folder, Group: f.Group, Source: f.Source, Hidden: f.Hidden})
	if err != nil {
		return nil, err
	}
	// One past the limit is enough to tell a filter that takes too many.
	ids, err := h.matchingIDs(ctx, uf, maxBulkFilterUsers+1)
	if err == nil && len(ids) > maxBulkFilterUsers {
		return nil, fieldErrValue("body.filter", "too_many_users", maxBulkFilterUsers)
	}
	return ids, err
}

// bulkDigest names a set of users: the SHA-256 of their ids in order, comma-separated. The
// preview by filter gives it, the action is done only to the set it names.
func bulkDigest(ids []int64) string {
	var b strings.Builder
	for i, id := range slices.Sorted(slices.Values(ids)) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// bulkPreview is what bulkUsers would do with the same body, done by nothing: the admin
// confirms what they see. A folder named is checked as the action checks it.
func (h *handlers) bulkPreview(ctx context.Context, in *bulkInput) (*bulkPreviewOutput, error) {
	ids, err := h.bulkTargets(ctx, in)
	if err != nil {
		return nil, err
	}
	opt := bulkOpt(in)
	if opt.Folder != nil {
		if _, err := h.d.Store.Q.GetFolder(ctx, *opt.Folder); errors.Is(err, sql.ErrNoRows) {
			return nil, fieldErr("body.folder_id", "folder_not_found")
		} else if err != nil {
			return nil, err
		}
	}
	if opt.Group != nil {
		if _, err := h.d.Store.Q.GetGroup(ctx, *opt.Group); errors.Is(err, sql.ErrNoRows) {
			return nil, fieldErr("body.group_id", "group_not_found")
		} else if err != nil {
			return nil, err
		}
	}
	plan, err := h.d.Users.BulkPlan(ctx, ids, in.Body.Action, opt)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &bulkPreviewOutput{}
	b := &out.Body
	b.Requested, b.Found, b.Missing, b.Changed, b.Unchanged = plan.Asked, plan.Found, plan.Asked-plan.Found, plan.Changed, plan.Found-plan.Changed
	b.Sample = make([]BulkSample, 0, len(plan.Sample))
	for _, c := range plan.Sample {
		s := BulkSample{UserID: c.User.ID, UserName: c.User.Name, State: c.State, ExpiresAt: store.TimePtr(c.User.ExpiresAt),
			Used: c.User.UsedUp + c.User.UsedDown, FolderID: store.Int64Ptr(c.User.FolderID)}
		if c.Group != 0 {
			s.GroupID = &c.Group
		}
		if in.Body.Action == domain.BulkExtend {
			s.ExpiresAfter = store.TimePtr(c.Expires)
		}
		b.Sample = append(b.Sample, s)
	}
	if plan.AtStake != nil {
		b.AtStake = &BulkAtStake{Active: plan.Active, WithBalance: int(plan.AtStake.WithBalance), Paying: int(plan.AtStake.Paying), Granted: int(plan.AtStake.Granted)}
	}
	if in.Body.Filter != nil {
		b.Digest = bulkDigest(ids)
	}
	return out, nil
}

func (h *handlers) bulkUsers(ctx context.Context, in *bulkInput) (*bulkOutput, error) {
	// By filter, the admin confirmed the set the preview named: without it nothing is done (a
	// bare filter would reach whoever matches, unseen), and another set now (users came, went
	// or changed since the preview) is asked again rather than done to users nobody counted.
	if in.Body.Filter != nil && in.Body.Expect == "" {
		return nil, fieldErr("body.expect", "expect_required")
	}
	ids, err := h.bulkTargets(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.Body.Filter != nil && bulkDigest(ids) != in.Body.Expect {
		return nil, huma.Error409Conflict("filter_changed")
	}
	// One transaction for the list: it is applied whole or not at all.
	opt := bulkOpt(in)
	details := map[string]any{"requested": len(ids)}
	if f := in.Body.Filter; f != nil {
		details["filter"] = f
	}
	if opt.Folder != nil {
		details["folder"] = *opt.Folder
	}
	if opt.Group != nil {
		details["group"] = *opt.Group
	}
	n, err := h.d.Users.Bulk(ctx, ids, in.Body.Action, opt)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &bulkOutput{}
	out.Body.Affected = n
	details["count"] = n
	h.audit(ctx, sessionOf(ctx).AdminID, "user.bulk_"+in.Body.Action, "user", "", details)
	return out, nil
}

func (h *handlers) userTraffic(ctx context.Context, in *trafficInput) (*trafficOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	out := &trafficOutput{}
	out.Body.Points = []TrafficPoint{}
	daily, since := trafficSince(h.d.Now(), in.Range)
	if daily {
		rows, err := h.d.Store.Q.UserTrafficDaily(ctx, db.UserTrafficDailyParams{UserID: in.ID, Day: since})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out.Body.Points = append(out.Body.Points, TrafficPoint{T: store.Time(r.Day * 86400), Up: r.Up, Down: r.Down})
		}
		return out, nil
	}
	rows, err := h.d.Store.Q.UserTrafficHourly(ctx, db.UserTrafficHourlyParams{UserID: in.ID, Hour: since})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out.Body.Points = append(out.Body.Points, TrafficPoint{T: store.Time(r.Hour * 3600), Up: r.Up, Down: r.Down})
	}
	return out, nil
}

func (h *handlers) userDevices(ctx context.Context, in *userIDInput) (*devicesOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	rows, err := h.d.Store.Q.ListUserDevices(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	slots, err := h.d.Store.Q.ListUserSlots(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	live := userEnv{online: h.online()}.liveIPs(slots)
	out := &devicesOutput{Body: []DeviceView{}}
	for _, d := range rows {
		out.Body = append(out.Body, DeviceView{IP: d.Ip, FirstSeen: store.Time(d.FirstSeen), LastSeen: store.Time(d.LastSeen), Online: slices.Contains(live, d.Ip)})
	}
	return out, nil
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
