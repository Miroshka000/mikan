package api

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// What an addon of protocol v3 did, for its admin (spec §6.9): the changes it made, what it read of
// personal data and was refused, what it wrote as the bot, the hosts it went to and what is left of its
// budgets. Beside them stands the one budget he may lower at any time, that of the traffic outside
// (§4.6). Both are his own session's: hosts and details come from the addon, and a support operator sees
// them at no level.

const (
	activityChanges = 50
	// activityHosts bounds the hosts of an answer, as an addon can make up any number of names.
	activityHosts = 200
	// activityRefusals bounds the refusals, as it can try every operation in several wrong ways.
	activityRefusals = 200
)

type addonActivityInput struct {
	IID    string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Days   int    `query:"days" enum:"1,7,30" default:"7" doc:"За сколько суток, считая до этого часа"`
	Before int64  `query:"before" minimum:"0" default:"0" doc:"Изменения до этого номера (changes.next). Тогда в ответе только они, остальное пусто; 0 — всё, с самых новых изменений"`
}

type addonActivityOutput struct{ Body AddonActivityView }

// AddonActivityView is what an installation did in a period. The names of hosts and the details of the
// changes come from the addon and are plain text: whoever shows them escapes them and makes no links.
type AddonActivityView struct {
	Since       time.Time              `json:"since"`
	Changes     AddonChangesView       `json:"changes"`
	Hours       []AddonHourView        `json:"hours" doc:"Часы, в которые аддон что-то делал, по порядку"`
	Reads       []AddonReadView        `json:"reads" doc:"Чтения персональных данных; отстают до минуты"`
	Refusals    []AddonRefusedCallView `json:"refusals" doc:"В чём панель аддону отказала: до 200 пар кода и операции, сначала самые частые"`
	RefusalsAll int64                  `json:"refusals_all" doc:"Сколько таких пар всего"`
	Messages    []AddonBotUseView      `json:"messages" doc:"Что аддон делал от имени бота"`
	Hosts       []AddonHostView        `json:"hosts" doc:"До 200 хостов: сначала с большим объёмом, потом с большим числом отказов"`
	HostsAll    int64                  `json:"hosts_all" doc:"Сколько хостов всего"`
	Budgets     []AddonBudgetView      `json:"budgets" doc:"Бюджеты прав с окном от часа и их расход сейчас"`
	Egress      AddonEgressLimitView   `json:"egress"`
}

// AddonChangesView is a page of the journal of what an addon changed.
type AddonChangesView struct {
	Items []AuditEntry `json:"items" doc:"От новых к старым"`
	Next  int64        `json:"next" doc:"Передайте как before за следующей страницей; 0 — это всё"`
}

// AddonHourView is what an installation did in an hour.
type AddonHourView struct {
	Hour     time.Time `json:"hour"`
	Objects  int64     `json:"objects" doc:"Прочитано объектов с персональными данными"`
	Refused  int64     `json:"refused" doc:"Отказов API и бота, несостоявшихся соединений и запросов наружу"`
	Messages int64     `json:"messages" doc:"Сообщений бота: отправлено, изменено и удалено"`
	Bytes    int64     `json:"bytes" doc:"Трафик наружу в обе стороны"`
}

// AddonReadView is what an installation read under a scope.
type AddonReadView struct {
	Scope    string `json:"scope" doc:"Область; payment.provider — счета и уведомления платёжного аддона"`
	Selector string `json:"selector,omitempty" doc:"Селектор, который открыл объекты; нет — у области селекторов нет"`
	Calls    int64  `json:"calls" doc:"Ответов, пачек событий и апдейтов бота, элементов оплаты"`
	Objects  int64  `json:"objects" doc:"Объектов с персональными данными в них"`
}

// AddonRefusedCallView is what an installation was refused.
type AddonRefusedCallView struct {
	Code      string `json:"code" doc:"Код отказа или статус, например 422"`
	Operation string `json:"operation" doc:"operationId; other — не из контракта, вызов без годного токена или операции сверх предела часа"`
	Calls     int64  `json:"calls"`
}

// AddonBotUseView is what an installation did as the bot.
type AddonBotUseView struct {
	Kind string `json:"kind" doc:"sent, edited, deleted или refused:<код или статус Telegram>"`
	N    int64  `json:"n"`
}

// AddonHostView is a host an installation went to, or was not let to.
type AddonHostView struct {
	Host       string   `json:"host" doc:"Имя от аддона или маска из манифеста; other — имена сверх предела часа"`
	Port       int32    `json:"port" doc:"0 — разные порты"`
	Conns      int64    `json:"conns" doc:"Состоявшихся соединений и запросов"`
	Failed     int64    `json:"failed" doc:"Отказов и сбоев"`
	Failures   []string `json:"failures" doc:"Их коды из справочника egress"`
	Up         int64    `json:"up"`
	Down       int64    `json:"down"`
	WithSecret int64    `json:"with_secret" doc:"Запросов с секретом аддона"`
}

// AddonBudgetView is a budget of a scope in its window now.
type AddonBudgetView struct {
	Scope string    `json:"scope"`
	Name  string    `json:"name"`
	Used  int64     `json:"used"`
	Limit int64     `json:"limit"`
	Unit  string    `json:"unit"`
	Ends  time.Time `json:"ends" doc:"Когда бюджет снова полон"`
}

// AddonEgressLimitView is the budget of the traffic outside of an installation.
type AddonEgressLimitView struct {
	MiBPerDay   int64  `json:"mib_per_day" doc:"Сколько МиБ в сутки действует; 0 — наружу нельзя"`
	TierMiB     int64  `json:"tier_mib_per_day" doc:"Предел уровня: больше не дать. 0 — у аддона нет хостов"`
	LoweredTo   *int32 `json:"lowered_to,omitempty" doc:"Предел, который поставил админ; нет — действует предел уровня"`
	UsedBytes   int64  `json:"used_bytes" doc:"Израсходовано за сутки UTC"`
	NeedsReauth bool   `json:"requires_reauth" doc:"Поднять предел — с паролем и кодом 2FA, если она включена"`
}

type addonEgressLimitInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		MiBPerDay *int32 `json:"mib_per_day" minimum:"0" doc:"МиБ в сутки, не больше предела уровня; 0 закрывает выход, null возвращает предел уровня"`
		Password  string `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если предел поднимается, а уровень прав аддона — crit"`
		TOTP      string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
}

type addonEgressLimitOutput struct{ Body AddonEgressLimitView }

func (h *handlers) registerAddonActivity() {
	op := sessionOps(tagAddonsV3)
	get := op("get-addon-activity", http.MethodGet, addonInstallPath+"/activity", "Что делал аддон", 0)
	get.Description = "Изменения, чтения персональных данных, отказы, сообщения бота и хосты за период, расход бюджетов сейчас. " +
		"Тел запросов и значений секретов здесь нет. Имена хостов и подробности изменений приходят от аддона: показывайте их простым текстом, без ссылок. Удалённая установка — 404."
	huma.Register(h.api, get, h.getAddonActivity)
	set := op("set-addon-egress-limit", http.MethodPatch, addonInstallPath+"/egress-limit", "Предел трафика аддона наружу", 0)
	set.Description = "Действует со следующего соединения, и для прокси, и для `net/fetch`. Снизить можно всегда. Выше предела уровня — 422 `egress_above_tier`. " +
		"Поднять сниженный предел или вернуть предел уровня у аддона с правами `crit` — с паролем и кодом 2FA. Предел тем временем изменили — 409 `permissions_changed`."
	huma.Register(h.api, set, h.setAddonEgressLimit)
}

func (h *handlers) getAddonActivity(ctx context.Context, in *addonActivityInput) (*addonActivityOutput, error) {
	if err := requireOwner(ctx, "days"); err != nil {
		return nil, err
	}
	card, err := h.addonCard(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	since := h.d.Now().UTC().Truncate(time.Hour).AddDate(0, 0, -in.Days)
	view := AddonActivityView{Since: since, Hours: []AddonHourView{}, Reads: []AddonReadView{}, Refusals: []AddonRefusedCallView{},
		Messages: []AddonBotUseView{}, Hosts: []AddonHostView{}, Budgets: []AddonBudgetView{}}
	if view.Changes, err = h.addonChanges(ctx, in.IID, in.Before, since); err != nil || in.Before > 0 {
		return &addonActivityOutput{Body: view}, err
	}
	for _, fill := range []func(context.Context, string, int64, *AddonActivityView) error{h.fillAddonHours, h.fillAddonCounts, h.fillAddonHosts} {
		if err := fill(ctx, in.IID, since.Unix(), &view); err != nil {
			return nil, err
		}
	}
	if view.Budgets, view.Egress, err = h.addonBudgets(ctx, card); err != nil {
		return nil, answerRefusal(err)
	}
	return &addonActivityOutput{Body: view}, nil
}

// addonChanges is a page of the lines of iid back to since. The query is bounded by the page and not by
// the time, which no index of an installation's lines has: the ids grow with it.
func (h *handlers) addonChanges(ctx context.Context, iid string, before int64, since time.Time) (AddonChangesView, error) {
	if before == 0 {
		before = 1 << 62
	}
	page := AddonChangesView{Items: []AuditEntry{}}
	rows, err := h.d.Store.Q.ListAddonAudit(ctx, db.ListAddonAuditParams{Iid: iid, BeforeID: before, Lim: activityChanges})
	if err != nil {
		return page, err
	}
	for _, r := range rows {
		if r.Ts < since.Unix() {
			return page, nil
		}
		page.Items = append(page.Items, auditEntry(r))
	}
	if len(rows) == activityChanges {
		page.Next = rows[len(rows)-1].ID
	}
	return page, nil
}

func (h *handlers) fillAddonHours(ctx context.Context, iid string, since int64, view *AddonActivityView) error {
	rows, err := h.d.Store.Q.ListAddonHours(ctx, db.ListAddonHoursParams{Iid: iid, Since: since, Ok: string(egress.CodeOK)})
	for _, r := range rows {
		view.Hours = append(view.Hours, AddonHourView{Hour: time.Unix(r.Hour, 0).UTC(), Objects: r.Objects, Refused: r.Refused, Messages: r.Messages, Bytes: r.Bytes})
	}
	return err
}

// fillAddonCounts has what iid read, was refused and did as the bot.
func (h *handlers) fillAddonCounts(ctx context.Context, iid string, since int64, view *AddonActivityView) error {
	reads, err := h.d.Store.Q.SumAddonReads(ctx, db.SumAddonReadsParams{Iid: iid, Since: since})
	if err != nil {
		return err
	}
	for _, r := range reads {
		view.Reads = append(view.Reads, AddonReadView(r))
	}
	refusals, err := h.d.Store.Q.SumAddonRefusals(ctx, db.SumAddonRefusalsParams{Iid: iid, Since: since, Lim: activityRefusals})
	if err != nil {
		return err
	}
	for _, r := range refusals {
		view.RefusalsAll = r.Refusals
		view.Refusals = append(view.Refusals, AddonRefusedCallView{Code: r.Code, Operation: r.Operation, Calls: r.Calls})
	}
	messages, err := h.d.Store.Q.SumAddonBotUse(ctx, db.SumAddonBotUseParams{Iid: iid, Since: since})
	for _, r := range messages {
		view.Messages = append(view.Messages, AddonBotUseView(r))
	}
	return err
}

func (h *handlers) fillAddonHosts(ctx context.Context, iid string, since int64, view *AddonActivityView) error {
	rows, err := h.d.Store.Q.SumAddonEgress(ctx, db.SumAddonEgressParams{Ok: string(egress.CodeOK), Iid: iid, Since: since, Lim: activityHosts})
	for _, r := range rows {
		view.HostsAll = r.Hosts
		view.Hosts = append(view.Hosts, AddonHostView{Host: r.Host, Port: r.Port, Conns: r.Conns, Failed: r.Failed, Failures: r.Failures,
			Up: r.Up, Down: r.Down, WithSecret: r.WithSecret})
	}
	return err
}

// addonBudgets are the budgets of card counted in the database, by the grant in force, with what the
// windows of now have spent, and that of the traffic outside.
func (h *handlers) addonBudgets(ctx context.Context, card v3store.InstallCard) ([]AddonBudgetView, AddonEgressLimitView, error) {
	now, iid := h.d.Now().UTC(), card.Install.IID
	limit, _, err := h.addonEgressLimit(ctx, card)
	if err != nil {
		return nil, limit, err
	}
	hour, day := now.Truncate(time.Hour).Unix(), egress.Day(now)
	rows, err := h.d.Store.Q.ListAddonBudgetUse(ctx, db.ListAddonBudgetUseParams{Iid: iid, Starts: []int64{hour, day}})
	if err != nil {
		return nil, limit, err
	}
	type counter struct {
		scope, budget string
		start         int64
	}
	used := make(map[counter]int64, len(rows))
	for _, r := range rows {
		used[counter{r.Scope, r.Budget, r.WindowStart}] = r.Used
	}
	for _, scope := range egresslog.ExhaustionScopes {
		limit.UsedBytes += used[counter{scope, spec.BudgetEgress, day}]
	}
	budgets := []AddonBudgetView{}
	if card.Install.Grant == nil {
		return budgets, limit, nil
	}
	held := card.Install.Grant.Permissions
	for _, scope := range spec.ScopeNames {
		for _, l := range spec.Scopes[scope].Limits {
			b := spec.Budgets[l.Name]
			most, given := held[scope].Limits[l.Name]
			window := v3auth.BudgetWindows[b.Window]
			if !given || !countedInWindow(b) || window < time.Hour {
				continue
			}
			start := now.Truncate(window)
			budgets = append(budgets, AddonBudgetView{Scope: scope, Name: l.Name, Used: used[counter{scope, l.Name, start.Unix()}], Limit: most,
				Unit: b.Unit, Ends: start.Add(window)})
		}
	}
	return budgets, limit, nil
}

// addonEgressLimit is the limit of the traffic outside of card, without what is spent of it, and what the
// admin left of it as the database holds it.
func (h *handlers) addonEgressLimit(ctx context.Context, card v3store.InstallCard) (AddonEgressLimitView, sql.NullInt32, error) {
	left, err := v3store.EgressLimit(ctx, h.d.Store.Q, card.Install.IID)
	if err != nil {
		return AddonEgressLimitView{}, left, err
	}
	var view AddonEgressLimitView
	current, err := currentTerms(card, time.Time{})
	if err != nil {
		return view, left, err
	}
	next, err := nextTerms(card, time.Time{})
	if err != nil {
		return view, left, err
	}
	for _, terms := range []*v3auth.GrantTerms{current, next} {
		if terms != nil { // the host may run either
			view.TierMiB = max(view.TierMiB, terms.EgressMiB())
			view.NeedsReauth = view.NeedsReauth || terms.Danger() >= spec.DangerCrit
		}
	}
	return view.lowered(left), left, nil
}

// lowered is v with the limit the admin left, NULL for that of the tier.
func (v AddonEgressLimitView) lowered(left sql.NullInt32) AddonEgressLimitView {
	v.MiBPerDay, v.LoweredTo = v.TierMiB, nil
	if left.Valid {
		v.MiBPerDay, v.LoweredTo = min(v.TierMiB, int64(left.Int32)), &left.Int32
	}
	return v
}

func (h *handlers) setAddonEgressLimit(ctx context.Context, in *addonEgressLimitInput) (*addonEgressLimitOutput, error) {
	if err := requireOwner(ctx, "mib_per_day"); err != nil {
		return nil, err
	}
	card, err := h.addonCard(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	view, was, err := h.addonEgressLimit(ctx, card)
	if err != nil {
		return nil, answerRefusal(err)
	}
	var left sql.NullInt32
	if in.Body.MiBPerDay != nil {
		left = sql.NullInt32{Int32: *in.Body.MiBPerDay, Valid: true}
	}
	if int64(left.Int32) > view.TierMiB {
		return nil, fieldErrValue("body.mib_per_day", "egress_above_tier", view.TierMiB)
	}
	if left != was {
		if err := h.changeEgressLimit(ctx, in, view, was, left); err != nil {
			return nil, answerRefusal(err)
		}
	}
	_, view, err = h.addonBudgets(ctx, card)
	if err != nil {
		return nil, answerRefusal(err)
	}
	return &addonEgressLimitOutput{Body: view}, nil
}

// changeEgressLimit writes left in place of was, with the password for one that opens more than was did.
// Which of them opens more is told by the two alone: what the tier gives may change under them.
func (h *handlers) changeEgressLimit(ctx context.Context, in *addonEgressLimitInput, view AddonEgressLimitView, was, left sql.NullInt32) error {
	raised := was.Valid && (!left.Valid || left.Int32 > was.Int32)
	if raised && view.NeedsReauth {
		if err := h.confirmDanger(ctx, spec.DangerCrit, in.Body.Password, in.Body.TOTP); err != nil {
			return err
		}
	}
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		return v3store.SetEgressLimit(ctx, q, in.IID, was, left, sessionOf(ctx).AdminID, h.d.Now())
	})
	if err != nil {
		return err
	}
	h.d.AddonGrants.AfterChange() // the policy of the egress proxy and of net/fetch is made anew by it
	return nil
}
