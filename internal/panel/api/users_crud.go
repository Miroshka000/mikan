package api

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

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
		ExpiresAt  *time.Time `json:"expires_at,omitempty" doc:"Точная дата и время окончания срока; нельзя одновременно с term_days"`
		TemplateID int64      `json:"template_id,omitempty" minimum:"1" doc:"Шаблон клиентов, из которого взяты значения: только для журнала"`
		// CustomFields are values of the admin's own fields, by key.
		CustomFields map[string]string `json:"custom_fields,omitempty" maxProperties:"30" doc:"Значения своих полей по ключу; пустая строка — без значения"`
	}
}

type patchUserInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Name             *string                 `json:"name,omitempty" minLength:"1" maxLength:"100"`
		Contact          *string                 `json:"contact,omitempty" maxLength:"100"`
		Note             *string                 `json:"note,omitempty" maxLength:"2000"`
		Tags             *[]string               `json:"tags,omitempty" maxItems:"20"`
		Disabled         *bool                   `json:"disabled,omitempty"`
		TrafficLimit     *int64                  `json:"traffic_limit,omitempty" minimum:"0"`
		TrafficUnlimited bool                    `json:"traffic_unlimited,omitempty"`
		DeviceLimit      *int64                  `json:"device_limit,omitempty" minimum:"1" maximum:"100"`
		DevicesUnlimited bool                    `json:"devices_unlimited,omitempty"`
		DeviceMode       *string                 `json:"device_mode,omitempty" enum:"bound,online" doc:"Как считается лимит устройств: bound: привязанные устройства, online: любое число, считаются только одновременно онлайн"`
		IPLimit          *int64                  `json:"ip_limit,omitempty" minimum:"1" maximum:"1000" doc:"Лимит одновременных IP на всех нодах в режиме bound"`
		IPUnlimited      bool                    `json:"ip_unlimited,omitempty" doc:"Снять лимит одновременных IP"`
		SpeedLimit       *int64                  `json:"speed_limit,omitempty" minimum:"1" maximum:"100000" doc:"Скорость, Мбит/с в каждую сторону"`
		SpeedUnlimited   bool                    `json:"speed_unlimited,omitempty" doc:"Снять ограничение скорости"`
		FUP              *domain.UserFUPConfig   `json:"fup,omitempty" doc:"Переопределение FUP для клиента: inherit, off или custom"`
		Boost            *domain.UserBoostConfig `json:"boost,omitempty" doc:"Переопределение правил автобуста для клиента: inherit, off или custom"`
		ResetStrategy    *string                 `json:"reset_strategy,omitempty" enum:"none,month_start,period" doc:"Когда обнулять трафик этому клиенту: основной и групп со своим лимитом. Продление, смена тарифа и применение тарифа к выданным подпискам снова ставят сброс тарифа; с tariff_id в том же запросе действует этот. Начавшийся период остаётся: если по новому правилу он уже прошёл, трафик обнулится при ближайшей проверке"`
		ExpiresAt        *time.Time              `json:"expires_at,omitempty"`
		NeverExpires     bool                    `json:"never_expires,omitempty"`
		BillingDay       *int64                  `json:"billing_day,omitempty" minimum:"0" maximum:"31" doc:"День оплаты 1–31; 0 — убрать"`
		Inbounds         *[]int64                `json:"inbounds,omitempty"`
		TariffID         *int64                  `json:"tariff_id,omitempty" minimum:"1" doc:"Применить тариф: лимиты из тарифа, срок — от сегодня"`
		ClearTariff      bool                    `json:"clear_tariff,omitempty" doc:"Отвязать клиента от тарифа: лимиты и срок остаются, а серверы и группа тарифа больше не действуют. Нельзя вместе с tariff_id"`
		Hidden           *bool                   `json:"hidden,omitempty" doc:"Скрыть пользователя из списка или вернуть в него; доступ он не теряет"`
		FolderID         *int64                  `json:"folder_id,omitempty" minimum:"0" doc:"Положить в папку; 0 — убрать из папки"`
		GroupID          *int64                  `json:"group_id,omitempty" minimum:"0" doc:"Своя группа клиента: от неё зависят серверы и адреса, которые он видит; 0 — убрать свою, клиент вернётся в группу тарифа"`
		CustomFields     map[string]string       `json:"custom_fields,omitempty" maxProperties:"30" doc:"Значения своих полей по ключу, только названные; пустая строка стирает значение"`
		StartsOnConnect  *bool                   `json:"starts_on_connect,omitempty" doc:"true — срок ждёт первого подключения (только у не подключавшегося, со сроком впереди: иначе 422 already_connected, no_term_end, term_ended); false — запустить ждущий срок сейчас. Дата окончания, заданная вручную (expires_at, never_expires), тоже запускает его и остаётся как задана"`
	}
}

type extendInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Days   int64 `json:"days,omitempty" minimum:"0" maximum:"3650"`
		Months int   `json:"months,omitempty" minimum:"0" maximum:"36" doc:"Месяцами: до дня оплаты или того же числа"`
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

func (h *handlers) createUser(ctx context.Context, in *createUserInput) (*userOutput, error) {
	if err := addonFieldsOnly(ctx, in.Body, addonUserCreateFields); err != nil {
		return nil, err
	}
	if err := addonTariffAllowed(ctx, in.Body.TariffID); err != nil {
		return nil, err
	}
	if err := addonShownName(ctx, "name", in.Body.Name, ""); err != nil {
		return nil, err
	}
	if err := validateClientExpiry(in.Body.TermDays, in.Body.ExpiresAt); err != nil {
		return nil, err
	}
	spec := in.Body.spec()
	spec.ExpiresAt = in.Body.ExpiresAt
	var err error
	if spec.CustomFields, err = h.checkUserFields(ctx, in.Body.CustomFields); err != nil {
		return nil, err
	}
	u, err := h.d.Users.CreateClient(ctx, in.Body.Name, in.Body.Contact, spec)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fieldErr("body.tariff_id", "tariff_not_found")
	}
	if err == nil {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.create", "user", strconv.FormatInt(u.ID, 10), byTemplate(map[string]any{"tariff_id": in.Body.TariffID}, in.Body.TemplateID))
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
	if err := addonFieldsOnly(ctx, b, addonUserWriteFields); err != nil {
		return nil, err
	}
	if b.ExpiresAt != nil && (b.ExpiresAt.Year() < 0 || b.ExpiresAt.Year() > 9999) {
		return nil, fieldErr("body.expires_at", "bad_expiry")
	}
	if b.ClearTariff && b.TariffID != nil {
		return nil, fieldErr("body.clear_tariff", "tariff_conflict")
	}
	p := userPatch(in)
	// A rename is written down with the old name: the journal is where the admin finds who
	// a user was called before, so the rename is not made without it. A user that is not
	// there has none, and the update below answers 404 for it.
	var before string
	if b.Name != nil {
		old, err := h.d.Users.Get(ctx, in.ID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		before = old.Name
		if err := addonShownName(ctx, "name", *b.Name, before); err != nil {
			return nil, err
		}
	}
	fields, err := h.checkUserFields(ctx, b.CustomFields)
	if err != nil {
		return nil, err
	}
	var u db.User
	// Only the own fields: nothing of the user's access changes, so nothing is told to the nodes.
	if p == (domain.Patch{}) && b.CustomFields != nil {
		u, err = h.d.Users.SetFields(ctx, in.ID, fields)
	} else {
		if len(fields) > 0 {
			p.CustomFields = &fields
		}
		u, err = h.d.Users.Update(ctx, in.ID, p)
	}
	if err == nil {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.update", "user", strconv.FormatInt(in.ID, 10), addonUserAudit(ctx, in, userUpdateAudit(in, u, before)))
	}
	return h.userResult(ctx, u, err)
}

// userPatch is the change the body asks of the user, in the domain's terms: 0 as the folder,
// the group or the billing day takes the user's away.
func userPatch(in *patchUserInput) domain.Patch {
	b := in.Body
	p := domain.Patch{
		Name: b.Name, Contact: b.Contact, Note: b.Note, Tags: b.Tags, Disabled: b.Disabled,
		TrafficLimit: b.TrafficLimit, ClearTrafficLimit: b.TrafficUnlimited,
		DeviceLimit: b.DeviceLimit, ClearDeviceLimit: b.DevicesUnlimited, DeviceMode: b.DeviceMode,
		IPLimit: b.IPLimit, ClearIPLimit: b.IPUnlimited,
		SpeedLimit: b.SpeedLimit, ClearSpeedLimit: b.SpeedUnlimited, FUP: b.FUP, Boost: b.Boost, ResetStrategy: b.ResetStrategy,
		ExpiresAt: b.ExpiresAt, ClearExpiry: b.NeverExpires, Inbounds: b.Inbounds, TariffID: b.TariffID, ClearTariff: b.ClearTariff, Hidden: b.Hidden,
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
	return p
}

// userUpdateAudit is what the audit log keeps of a change of user u: the name it had before,
// when the request renamed it, and the keys of the admin's own fields the request named.
func userUpdateAudit(in *patchUserInput, u db.User, before string) any {
	b := in.Body
	var details map[string]any
	if b.Name != nil && u.Name != before {
		details = map[string]any{"name": u.Name, "name_was": before}
	}
	if b.ClearTariff {
		if details == nil {
			details = map[string]any{}
		}
		details["clear_tariff"] = true
	}
	if len(b.CustomFields) > 0 {
		if details == nil {
			details = map[string]any{}
		}
		details["custom_fields"] = slices.Sorted(maps.Keys(b.CustomFields))
	}
	if details == nil {
		// A nil any, not a nil map inside one: the journal then stores no details.
		return nil
	}
	return details
}

// addonUserAudit adds to details what an addon has set by the change in: the fields, and what decides the
// access of the subscription as it is now.
func addonUserAudit(ctx context.Context, in *patchUserInput, details any) any {
	if _, ok := v3auth.PrincipalOf(ctx); !ok {
		return details
	}
	told, _ := details.(map[string]any)
	if told == nil {
		told = map[string]any{}
	}
	b, fields := in.Body, []string{}
	for _, f := range []struct {
		name string
		set  bool
	}{{"disabled", b.Disabled != nil}, {"folder_id", b.FolderID != nil}, {"group_id", b.GroupID != nil}, {"name", b.Name != nil}, {"tags", b.Tags != nil}} {
		if f.set {
			fields = append(fields, f.name)
		}
	}
	told["fields"] = fields
	if b.Disabled != nil {
		told["disabled"] = *b.Disabled
	}
	if b.GroupID != nil {
		told["group_id"] = *b.GroupID
	}
	return told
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
	// the subscribers is not shown: whether it went would tell it whether there is one. An addon
	// knows of the account by its handle, and without the message the subscriber would be left
	// with no link: the addon does not get it.
	if _, addon := v3auth.PrincipalOf(ctx); notify && !addon && hidesPeople(ctx) {
		return nil, peopleDenied(ctx)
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
