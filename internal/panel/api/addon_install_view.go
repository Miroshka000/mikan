package api

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
)

// AddonInstallBrief is an installation in the list. Names and texts are plain: whoever shows them
// escapes them.
type AddonInstallBrief struct {
	IID         string     `json:"iid"`
	Ref         string     `json:"ref" doc:"Издатель и имя: <ns>/<имя>"`
	Name        AddonWords `json:"name" doc:"Название из манифеста, слова автора; пусто — эта версия панели манифест уже не принимает"`
	Version     string     `json:"version" doc:"Версия, которая работает или ставится"`
	Tier        string     `json:"tier" enum:"official,verified,community,local"`
	SourceKind  string     `json:"source_kind" enum:"catalog,registry,source,local" doc:"Откуда установка: каталог mikan, реестр сообщества, источник админа или свой аддон"`
	Source      string     `json:"source,omitempty" doc:"Название источника, который добавил админ"`
	PublisherFP string     `json:"publisher_fp,omitempty" doc:"Отпечаток ключа издателя; нет — свой аддон без подписи"`

	State       string            `json:"state" enum:"pending_consent,installing,running,degraded,suspended,stopped,crashloop,revoked,outdated" doc:"degraded — работает с ошибками, почему — в degraded"`
	StateReason string            `json:"state_reason,omitempty" doc:"Почему установка не работает. suspended: admin, emergency_stop, dev_mode; revoked: revoked, key_revoked; stopped: admin или причина сервера"`
	Degraded    []string          `json:"degraded" doc:"session_stale — аддон давно не обновлял сессию; lane_silent — не забирает работу; migrate_failed — не перенёс данные после обновления; reported — сам сообщил о проблеме; check_failed — последняя проверка не прошла"`
	Danger      string            `json:"danger,omitempty" enum:"low,sens,crit" doc:"Уровень всех прав вместе. crit и тогда, когда панель не может его узнать (refused)"`
	Holder      bool              `json:"holder" doc:"Аддон — держатель бота: пока он не работает, бот молчит"`
	Payment     bool              `json:"payment" doc:"Аддон принимает оплату: пока он не работает, его способ оплаты недоступен"`
	Update      *AddonUpdateBrief `json:"update,omitempty" doc:"Одобренное обновление, которое сервер ещё не запустил"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// AddonUpdateBrief is an approved update that has not taken over yet.
type AddonUpdateBrief struct {
	Version string `json:"version"`
	State   string `json:"state" enum:"active,suspended"`
	Reason  string `json:"reason,omitempty" enum:"admin,emergency_stop,revoked,key_revoked,outdated,dev_mode"`
}

// AddonInstallView is the card of an installation.
type AddonInstallView struct {
	AddonInstallBrief
	Description AddonWords        `json:"description" doc:"Описание из манифеста, слова автора"`
	Homepage    string            `json:"homepage,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	Grant       *AddonGrantView   `json:"grant,omitempty" doc:"Права работающей версии"`
	NextGrant   *AddonGrantView   `json:"next_grant,omitempty" doc:"Права одобренного обновления: заменят grant, когда новая версия заработает"`
	Diff        *AddonGrantDiff   `json:"diff,omitempty" doc:"Чем права обновления отличаются от нынешних"`
	Health      *AddonHealthView  `json:"health,omitempty" doc:"Нет — аддон ещё не прошёл рукопожатие"`
	Outcome     *AddonOutcomeView `json:"outcome,omitempty" doc:"Чем кончился последний запуск, о котором панель просила сервер"`
}

// AddonGrantView is a slot of the grant of an installation.
type AddonGrantView struct {
	Version        string              `json:"version"`
	Digest         string              `json:"digest"`
	Rev            int64               `json:"rev" doc:"rev прав: с ним идёт их изменение"`
	State          string              `json:"state" enum:"active,suspended"`
	Reason         string              `json:"reason,omitempty" enum:"admin,emergency_stop,revoked,key_revoked,outdated,dev_mode"`
	SuspendedAt    *time.Time          `json:"suspended_at,omitempty"`
	ApprovedAt     time.Time           `json:"approved_at"`
	DevUntil       *time.Time          `json:"dev_until,omitempty" doc:"Права одобрены в режиме разработчика и действуют до этого времени"`
	Danger         string              `json:"danger" enum:"low,sens,crit"`
	RequiresReauth bool                `json:"requires_reauth" doc:"Вернуть приостановленное — с паролем и кодом 2FA, если она включена"`
	Contacts       AddonContactsView   `json:"contacts"`
	Scopes         []AddonScopeView    `json:"scopes" doc:"Все области, которые просит манифест: данные (given) и нет"`
	Events         []string            `json:"events" doc:"Типы событий, которые получает аддон"`
	Inactive       []AddonInactiveView `json:"inactive" doc:"Что есть в манифесте, но пока не работает"`
	Refused        string              `json:"refused,omitempty" doc:"Код, с которым эта версия панели не принимает манифест. Права тогда можно только сузить: сколько просит манифест, неизвестно"`
}

// AddonContactsView is the window of contacts of a grant.
type AddonContactsView struct {
	WindowDays int `json:"window_days" doc:"Сколько дней после обращения человек остаётся контактом аддона"`
	MaxDays    int `json:"max_days,omitempty" doc:"Сколько просит манифест: больше не дать"`
}

// AddonScopeView is a scope as the admin gave it, or as he may give it.
type AddonScopeView struct {
	Scope    string     `json:"scope"`
	Title    AddonWords `json:"title"`
	Text     AddonWords `json:"text" doc:"Что право даёт аддону, как в окне согласия"`
	Why      AddonWords `json:"why" doc:"Зачем право аддону, слова автора"`
	Danger   string     `json:"danger,omitempty" enum:"low,sens,crit"`
	Given    bool       `json:"given" doc:"false — у аддона права нет; остальное тогда говорит, каким оно было бы"`
	Optional bool       `json:"optional" doc:"false — без права аддон не работает, как считает автор; забрать его всё равно можно"`
	Refused  string     `json:"refused,omitempty" doc:"Почему право сейчас не дать: dev_mode_off, scope_exclusive, tier_denied; segment_required — сначала задать условия сегмента"`

	Objects   string           `json:"objects,omitempty" doc:"Чьи объекты открывает право (селектор); нет — у области объектов нет"`
	CountsAs  string           `json:"counts_as,omitempty" doc:"Как право считается на деле: сегмент по полю, которое аддон меняет сам, — это all"`
	Selectors []string         `json:"selectors,omitempty" doc:"Из чего можно выбрать objects"`
	Segment   *spec.Segment    `json:"segment,omitempty" doc:"Условия сегмента"`
	Fields    []AddonFieldView `json:"fields,omitempty" doc:"Классы полей сверх базового"`
	Limits    []AddonLimitView `json:"limits,omitempty"`
	Lists     []AddonListView  `json:"lists,omitempty" doc:"Списки, которые задаёт админ: пустой ничего не разрешает"`
	Ranges    []AddonRangeView `json:"ranges,omitempty" doc:"Границы цен, которые задаёт админ: валюты нет — цен в ней аддон не ставит"`
}

// AddonFieldView is a class of fields of a scope.
type AddonFieldView struct {
	Class string `json:"class" enum:"pii,credential"`
	Given bool   `json:"given"`
}

// AddonLimitView is a budget of a scope with a number.
type AddonLimitView struct {
	Name   string `json:"name"`
	Value  int64  `json:"value" doc:"Сколько дано, в единице unit; 0 — ничего"`
	Max    *int64 `json:"max,omitempty" doc:"Сколько просит манифест: больше не дать"`
	Unit   string `json:"unit" doc:"Единица из справочника бюджетов: bytes — байты, minor_currency — сотые валюты баланса"`
	Window string `json:"window,omitempty" enum:"1s,1m,1h,1d" doc:"За какое время считается; нет — предел одного действия"`
}

// AddonListView is a budget of a scope that is a list of ids.
type AddonListView struct {
	Name   string  `json:"name"`
	Chosen []int64 `json:"chosen"`
}

// AddonRangeView is a budget of a scope that bounds a price by currency.
type AddonRangeView struct {
	Name   string             `json:"name"`
	Chosen v3auth.PriceRanges `json:"chosen" doc:"По валютам, в минимальных единицах"`
}

// AddonInactiveView is a contribution or a scope of the manifest that waits (§3.4).
type AddonInactiveView struct {
	Point  string `json:"point,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Reason string `json:"reason" enum:"phase,unsupported"`
}

// AddonGrantDiff is how an approved update changes the grant.
type AddonGrantDiff struct {
	Added    []AddonGrantChange `json:"added"`
	Widened  []AddonGrantChange `json:"widened"`
	Removed  []AddonGrantChange `json:"removed"`
	Narrowed []AddonGrantChange `json:"narrowed"`
}

// AddonGrantChange is one change of a grant.
type AddonGrantChange struct {
	Axis  string `json:"axis" doc:"Что изменилось: scope, objects, segment, fields, limit, list, range, contacts, egress, settings, links, secret, contribution, runtime, publisher и их части"`
	Scope string `json:"scope,omitempty"`
	Item  string `json:"item,omitempty" doc:"Что именно: бюджет, хост, секрет, путь contributes"`
	Old   string `json:"old,omitempty"`
	New   string `json:"new,omitempty"`
}

// addonBrief is an installation of the list, with what terms, those of the grant in force, tell.
func addonBrief(card v3store.InstallCard, terms *v3auth.GrantTerms, health inbox.Health) AddonInstallBrief {
	inst := card.Install
	b := AddonInstallBrief{IID: inst.IID, Ref: inst.Ref, Version: inst.Version, Tier: string(inst.Tier), SourceKind: string(inst.SourceKind),
		Source: card.Source, PublisherFP: card.PublisherFP, State: string(health.Shown(inst.State)), StateReason: inst.StateReason,
		Degraded: make([]string, 0, len(health.Degraded)), UpdatedAt: card.UpdatedAt.UTC()}
	for _, reason := range health.Degraded {
		b.Degraded = append(b.Degraded, string(reason))
	}
	if terms != nil {
		b.Name, b.Danger = addonWords(terms.Texts().Name), terms.Danger().String()
		b.Holder, b.Payment = holdsBot(inst), terms.Contributes(paymentPath)
	}
	if inst.Next != nil {
		b.Update = &AddonUpdateBrief{Version: card.Next.Version, State: string(inst.Next.State), Reason: string(inst.Next.Reason)}
	}
	return b
}

// scopeBotHolder is the scope of the one holder of the bot (§8.2), and paymentPath the path of
// contributes of a payment adapter (§8.14).
const (
	scopeBotHolder = "bot:holder"
	paymentPath    = "payment"
)

func holdsBot(inst v3auth.Install) bool {
	if inst.Grant == nil {
		return false
	}
	_, holds := inst.Grant.Permissions[scopeBotHolder]
	return holds
}

// addonInstallView is the card for the admin of the request.
func (h *handlers) addonInstallView(ctx context.Context, card v3store.InstallCard) (AddonInstallView, error) {
	inst := card.Install
	healths, err := h.addonHealths(ctx, []string{inst.IID})
	if err != nil {
		return AddonInstallView{}, err
	}
	until, err := h.d.AddonGrants.DevModeUntil(ctx, h.d.Store.Q, sessionOf(ctx).AdminID)
	if err != nil {
		return AddonInstallView{}, err
	}
	terms, err := currentTerms(card, until)
	if err != nil {
		return AddonInstallView{}, err
	}
	health, seen := healths[inst.IID]
	view := AddonInstallView{AddonInstallBrief: addonBrief(card, terms, health), CreatedAt: card.CreatedAt.UTC(), Outcome: h.addonOutcome(card)}
	if seen {
		view.Health = healthView(health)
	}
	if terms == nil {
		return view, nil
	}
	view.Description, view.Homepage = addonWords(terms.Texts().Description), terms.Texts().Homepage
	if view.Grant, err = grantView(*inst.Grant, *card.Current, terms); err != nil {
		return AddonInstallView{}, err
	}
	next, err := nextTerms(card, until)
	if err != nil || next == nil {
		return view, err
	}
	view.Diff = diffView(terms.DiffTo(next))
	view.NextGrant, err = grantView(*inst.Next, *card.Next, next)
	return view, err
}

func grantView(g v3auth.GrantRecord, build v3store.CardBuild, terms *v3auth.GrantTerms) (*AddonGrantView, error) {
	danger := terms.Danger()
	v := &AddonGrantView{Version: build.Version, Digest: g.Digest, Rev: g.Rev, State: string(g.State), Reason: string(g.Reason),
		SuspendedAt: timeOrNil(g.SuspendedAt), ApprovedAt: build.ApprovedAt.UTC(), DevUntil: timeOrNil(g.DevUntil),
		Danger: danger.String(), RequiresReauth: danger >= spec.DangerCrit,
		Contacts: AddonContactsView{WindowDays: g.ContactsWindowDays, MaxDays: terms.ContactsMax()},
		Events:   append([]string{}, g.Events...), Inactive: make([]AddonInactiveView, 0, len(g.Inactive))}
	for _, in := range g.Inactive {
		v.Inactive = append(v.Inactive, AddonInactiveView(in))
	}
	if refused := terms.Refused(); refused != nil {
		v.Refused = refused.Code
	}
	scopes, err := terms.Scopes()
	if err != nil {
		return nil, err
	}
	v.Scopes = make([]AddonScopeView, 0, len(scopes))
	for _, s := range scopes {
		v.Scopes = append(v.Scopes, scopeView(s))
	}
	return v, nil
}

func scopeView(s v3auth.TermsScope) AddonScopeView {
	p := s.Permission
	title := spec.Scopes[p.Scope].Title
	_, refused := giveRefusal(s.Refused)
	v := AddonScopeView{Scope: p.Scope, Title: AddonWords{Ru: title.Ru, En: title.En}, Text: addonWords(s.Text), Why: addonWords(s.Why),
		Danger: s.Danger.String(), Given: s.Given, Optional: s.Optional, Refused: refused, Objects: string(p.Objects)}
	if s.CountsAs != p.Objects {
		v.CountsAs = string(s.CountsAs)
	}
	for _, objects := range s.Selectors() {
		v.Selectors = append(v.Selectors, string(objects))
	}
	if !p.Segment.Empty() {
		v.Segment = &p.Segment
	}
	v.Fields = fieldViews(s)
	v.Limits, v.Lists, v.Ranges = budgetViews(s)
	return v
}

// fieldViews are the classes the scope has and those the manifest asks besides.
func fieldViews(s v3auth.TermsScope) []AddonFieldView {
	var out []AddonFieldView
	for _, class := range s.Permission.Fields {
		out = append(out, AddonFieldView{Class: string(class), Given: s.Given})
	}
	if s.Asked == nil {
		return out
	}
	for _, class := range s.Asked.Fields {
		if !slices.Contains(s.Permission.Fields, class) {
			out = append(out, AddonFieldView{Class: string(class)})
		}
	}
	return out
}

// budgetViews are the budgets of the scope by their kind, in the order of scopes.yaml.
func budgetViews(s v3auth.TermsScope) (limits []AddonLimitView, lists []AddonListView, ranges []AddonRangeView) {
	p := s.Permission
	for _, l := range spec.Scopes[p.Scope].Limits {
		budget := spec.Budgets[l.Name]
		switch n, numbered := p.Limits[l.Name]; {
		case numbered:
			view := AddonLimitView{Name: l.Name, Value: n, Unit: budget.Unit, Window: budget.Window}
			if s.Asked != nil {
				most := s.Asked.Limits[l.Name]
				view.Max = &most
			}
			limits = append(limits, view)
		case budget.Kind == v3auth.BudgetList:
			lists = append(lists, AddonListView{Name: l.Name, Chosen: append([]int64{}, p.Lists[l.Name]...)})
		case budget.Kind == v3auth.BudgetRange:
			chosen := v3auth.PriceRanges{}
			for _, r := range p.Ranges[l.Name] {
				chosen[r.Currency] = v3auth.PriceBounds{Min: r.Min, Max: r.Max}
			}
			ranges = append(ranges, AddonRangeView{Name: l.Name, Chosen: chosen})
		}
	}
	return limits, lists, ranges
}

func diffView(d spec.GrantDiff) *AddonGrantDiff {
	list := func(entries []spec.DiffEntry) []AddonGrantChange {
		out := make([]AddonGrantChange, 0, len(entries))
		for _, e := range entries {
			out = append(out, AddonGrantChange{Axis: string(e.Axis), Scope: e.Scope, Item: e.Item, Old: e.Old, New: e.New})
		}
		return out
	}
	return &AddonGrantDiff{Added: list(d.Added), Widened: list(d.Widened), Removed: list(d.Removed), Narrowed: list(d.Narrowed)}
}

// AddonOutcomeView is how the last build the host was asked to run went.
type AddonOutcomeView struct {
	State   string     `json:"state" enum:"done,failed,refused" doc:"done — новая сборка прошла рукопожатие; failed — не запустилась, сервер вернул прежнюю или остановил аддон; refused — сервер отказался её запускать"`
	Version string     `json:"version,omitempty" doc:"Версия этой сборки; нет — её прав у установки уже нет"`
	Code    string     `json:"code,omitempty"`
	Text    AddonWords `json:"text" doc:"Что значит code"`
	Error   string     `json:"error,omitempty" doc:"Строка сервера о сбое"`
}

// outcomeErrorMax bounds the host's own line of what went wrong.
const outcomeErrorMax = 500

// addonOutcome is what the host tells of the last build it was asked to run of the installation, nil
// for nothing.
func (h *handlers) addonOutcome(card v3store.InstallCard) *AddonOutcomeView {
	if h.d.AddonInstalls.Last == nil {
		return nil
	}
	last, ok := h.d.AddonInstalls.Last(card.Install.IID)
	if !ok {
		return nil
	}
	text := cmp.Or(v3host.CodeTexts[last.Code], spec.Errors[last.Code].Text)
	v := &AddonOutcomeView{State: string(last.State), Code: last.Code, Text: AddonWords{Ru: text.Ru, En: text.En}, Error: spec.CleanLine(last.Error, outcomeErrorMax)}
	switch inst := card.Install; {
	case inst.Grant != nil && inst.Grant.ManifestSHA256 == last.ManifestSHA256:
		v.Version = card.Current.Version
	case inst.Next != nil && inst.Next.ManifestSHA256 == last.ManifestSHA256:
		v.Version = card.Next.Version
	}
	return v
}

// AddonHealthView is what the panel knows of the process of an addon (§12.4).
type AddonHealthView struct {
	SessionAt   *time.Time          `json:"session_at,omitempty" doc:"Последнее рукопожатие: аддон повторяет его каждые 10–15 минут"`
	SDK         string              `json:"sdk,omitempty" doc:"На чём написан, по слову аддона"`
	Features    []string            `json:"features" doc:"Общие возможности панели и аддона"`
	Lanes       []AddonLaneView     `json:"lanes" doc:"Полосы очереди, в которых аддона ждут"`
	UnreadSince *time.Time          `json:"unread_since,omitempty" doc:"С какого времени аддон не прочитал события"`
	Report      *AddonReportView    `json:"report,omitempty" doc:"Что аддон сообщил о себе сам"`
	Check       *AddonCheckView     `json:"check,omitempty" doc:"Итог последней проверки настроек"`
	Refusal     *AddonRefusalView   `json:"refusal,omitempty" doc:"Последний отказ в рукопожатии"`
	Migration   *AddonMigrationView `json:"migration,omitempty" doc:"Перенос данных аддона после обновления, пока он не закончен"`
}

// AddonLaneView is a lane of the inbox somebody waits in for the addon.
type AddonLaneView struct {
	Lane  string `json:"lane"`
	Works bool   `json:"works" doc:"Аддон забирает из неё работу"`
}

// AddonReportView is the last word of an addon on itself.
type AddonReportView struct {
	Status  string     `json:"status" enum:"ok,degraded"`
	Code    string     `json:"code,omitempty"`
	Message AddonWords `json:"message"`
	At      time.Time  `json:"at"`
}

// AddonCheckView is the outcome of the last check of an addon's settings.
type AddonCheckView struct {
	Status   string             `json:"status" enum:"ok,warn,fail"`
	Problems []AddonProblemView `json:"problems"`
	At       time.Time          `json:"at"`
}

// AddonProblemView is what an addon says of a field of its settings.
type AddonProblemView struct {
	Field   string     `json:"field,omitempty" doc:"Поле настроек; нет — о форме целиком"`
	Code    string     `json:"code"`
	Message AddonWords `json:"message"`
}

// AddonRefusalView is the last refusal of a handshake.
type AddonRefusalView struct {
	Code string     `json:"code"`
	Text AddonWords `json:"text"`
	At   time.Time  `json:"at"`
}

// AddonMigrationView is a move of an addon's data that is not over.
type AddonMigrationView struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Failures int    `json:"failures"`
	Code     string `json:"code,omitempty" doc:"Код последнего сбоя: свой у аддона или addon_timeout"`
	Failed   bool   `json:"failed" doc:"true — аддон больше не пробует, до следующего обновления"`
}

func healthView(health inbox.Health) *AddonHealthView {
	v := &AddonHealthView{SessionAt: timeOrNil(health.Session.At), SDK: health.Session.SDK, Features: append([]string{}, health.Session.Features...),
		Lanes: make([]AddonLaneView, 0, len(health.Lanes)), UnreadSince: timeOrNil(health.UnreadSince)}
	for _, lane := range health.Lanes {
		v.Lanes = append(v.Lanes, AddonLaneView(lane))
	}
	if r := health.Report; r.Status != "" {
		v.Report = &AddonReportView{Status: string(r.Status), Code: r.Code, Message: addonWords(manifest.Text(r.Message)), At: r.At.UTC()}
	}
	if c := health.Check; c.Status != "" {
		v.Check = &AddonCheckView{Status: string(c.Status), Problems: make([]AddonProblemView, 0, len(c.Problems)), At: c.At.UTC()}
		for _, p := range c.Problems {
			v.Check.Problems = append(v.Check.Problems, AddonProblemView{Field: p.Field, Code: p.Code, Message: addonWords(manifest.Text(p.Message))})
		}
	}
	if r := health.Refusal; r.Code != "" {
		text := spec.Errors[r.Code].Text
		v.Refusal = &AddonRefusalView{Code: r.Code, Text: AddonWords{Ru: text.Ru, En: text.En}, At: r.At.UTC()}
	}
	if m := health.Migration; m.From != "" {
		v.Migration = &AddonMigrationView{From: m.From, To: m.To, Failures: m.Failures, Code: m.Code, Failed: m.Failed()}
	}
	return v
}

// timeOrNil is t in UTC, nil for the zero time.
func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}
