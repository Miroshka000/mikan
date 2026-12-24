package api

import (
	"context"
	"slices"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// AddonInstallBrief is an installation in the list. Names and texts are plain: whoever shows them
// escapes them.
type AddonInstallBrief struct {
	IID         string     `json:"iid"`
	Ref         string     `json:"ref" doc:"Издатель и имя: <ns>/<имя>"`
	Name        AddonWords `json:"name" doc:"Название из манифеста, слова автора; пусто — эта версия панели манифест уже не принимает"`
	Version     string     `json:"version" doc:"Версия, которая работает или ставится"`
	Protocol    int        `json:"protocol" enum:"1,2,3" doc:"1 и 2 — аддон прежнего протокола: он не работает, его можно только удалить или поставить поверх версию v3"`
	Tier        string     `json:"tier" enum:"official,verified,community,local"`
	SourceKind  string     `json:"source_kind" enum:"catalog,registry,source,local" doc:"Откуда установка: каталог mikan, реестр сообщества, источник админа или свой аддон"`
	Source      string     `json:"source,omitempty" doc:"Название источника, который добавил админ"`
	PublisherFP string     `json:"publisher_fp,omitempty" doc:"Отпечаток ключа издателя; нет — свой аддон без подписи"`

	State       string            `json:"state" enum:"pending_consent,installing,running,degraded,suspended,stopped,crashloop,revoked,outdated" doc:"degraded — работает с ошибками, почему — в degraded"`
	StateReason string            `json:"state_reason,omitempty" doc:"Почему установка не работает. suspended: admin, emergency_stop, dev_mode; revoked: revoked, key_revoked; stopped: admin, protocol_removed (аддон v1 или v2) или причина сервера"`
	Degraded    []string          `json:"degraded" enum:"session_stale,lane_silent,migrate_failed,reported,check_failed,restarts,out_of_memory,not_isolated,adoption_failed" doc:"session_stale — аддон давно не обновлял сессию; lane_silent — не забирает работу; migrate_failed — не перенёс данные после обновления; reported — сам сообщил о проблеме; check_failed — последняя проверка не прошла. Что нашёл сервер: restarts — контейнер перезапускался несколько раз за 10 минут; out_of_memory — ему не хватило памяти; not_isolated — сервер остановил контейнер: пропали правила фаервола, которые отделяют аддоны. adoption_failed — аддон v1 или v2 не перешёл на v3, почему — в move_failure"`
	Danger      string            `json:"danger,omitempty" enum:"low,sens,crit" doc:"Уровень всех прав вместе. crit и тогда, когда панель не может его узнать (refused)"`
	Holder      bool              `json:"holder" doc:"Аддон — держатель бота: пока он не работает, бот молчит"`
	Payment     bool              `json:"payment" doc:"Аддон принимает оплату: пока он не работает, его способ оплаты недоступен"`
	Update      *AddonUpdateBrief `json:"update,omitempty" doc:"Одобренное обновление, которое сервер ещё не запустил"`
	MoveFailure *AddonMoveFailure `json:"move_failure,omitempty" doc:"Почему аддон v1 или v2 не перешёл на v3. Данные целы, панель пробует снова сама"`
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
	KeptBytes   *int64            `json:"kept_bytes,omitempty" doc:"Сколько байт хранит аддон v1 или v2; у аддонов v3 нет"`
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
	Refused  string     `json:"refused,omitempty" doc:"Почему право сейчас не дать: dev_mode_off, scope_exclusive, scope_needs_another, tier_denied; segment_required — сначала задать условия сегмента"`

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
	b := AddonInstallBrief{IID: inst.IID, Ref: inst.Ref, Version: inst.Version, Protocol: 3, Tier: string(inst.Tier), SourceKind: string(inst.SourceKind),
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
	view := AddonInstallView{AddonInstallBrief: addonBrief(card, terms, health), CreatedAt: card.CreatedAt.UTC(), Outcome: h.addonOutcome(card, health.Failure)}
	if seen {
		view.Health = healthView(health)
		if hidesPeople(ctx) {
			view.Health.hideWords()
		}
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

// timeOrNil is t in UTC, nil for the zero time.
func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}
