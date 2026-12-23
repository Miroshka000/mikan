package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// A change of what an installation may do (spec §4.8, §4.9): the admin takes a scope away, narrows it
// or gives more of what the manifest asks. Less than the grant holds takes no password, as less is
// what a stolen session may do; what is more takes that of its level (Р10). It holds from the addon's
// next request.

type addonGrantEditInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Rev                int64                     `json:"rev" minimum:"1" doc:"rev прав из карточки. Права с тех пор изменились — 409 permissions_changed"`
		Take               []string                  `json:"take,omitempty" maxItems:"100" doc:"Области, которые забрать"`
		Scopes             map[string]AddonScopeEdit `json:"scopes,omitempty" doc:"Области, которые изменить или дать. Чего нет, остаётся как было"`
		ContactsWindowDays int                       `json:"contacts_window_days,omitempty" minimum:"0" maximum:"365" doc:"Окно контактов в днях; 0 — не менять"`
		Password           string                    `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если права расширяются и уровень того, что даётся, — crit"`
		TOTP               string                    `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
}

// AddonScopeEdit is what the admin changes of a scope.
type AddonScopeEdit struct {
	Objects string                        `json:"objects,omitempty" doc:"Селектор из selectors карточки. Другой селектор сбрасывает условия сегмента"`
	Segment *spec.Segment                 `json:"segment,omitempty" doc:"Условия сегмента, хотя бы одно; только с objects segment"`
	Fields  []string                      `json:"fields,omitempty" doc:"Классы полей, которые дать; пустой список — ни одного"`
	Limits  map[string]int64              `json:"limits,omitempty" doc:"Бюджеты с числом, которые изменить"`
	Lists   map[string][]int64            `json:"lists,omitempty" doc:"Списки целиком: пустой ничего не разрешает"`
	Ranges  map[string]v3auth.PriceRanges `json:"ranges,omitempty" doc:"Границы цен целиком, по валютам, в минимальных единицах"`
}

func (h *handlers) registerAddonGrantEdit() {
	op := sessionOps(tagAddonsV3)("update-addon-grant", http.MethodPatch, addonInstallPath+"/grant", "Изменить права аддона", 0)
	op.Description = "Действует со следующего запроса аддона; о новых правах ему говорит элемент `grant.changed`. Забрать область, снизить бюджет, сузить селектор, список или границы можно без пароля: " +
		"это сужает и права одобренного обновления. Расширить права можно до того, что просит манифест: тарифы — из тех, что есть в панели, цены — в её валютах. " +
		"Если уровень того, что даётся, — `crit`, нужен пароль и код 2FA. Пока одобренное обновление не заработало, права не расширяются: 409 `update_waiting`; обновление, которое отозвали, не мешает. " +
		"Аддон, у которого забрали `bot:holder`, сервер перезапускает без токена бота. " +
		"Держателя бота так не сменить: 409 `scope_exclusive`; право, которое без него ничего не даёт, как `bot:notices`, — 409 `scope_needs_another`. Выбор, которого манифест не допускает, — 422 у поля: `choice_not_offered`, `choice_invalid`, `segment_required`. " +
		"Отвечает карточкой установки."
	huma.Register(h.api, op, h.updateAddonGrant)
}

func (h *handlers) updateAddonGrant(ctx context.Context, in *addonGrantEditInput) (*addonInstallOutput, error) {
	if err := requireOwner(ctx, "rev"); err != nil {
		return nil, err
	}
	card, err := h.addonCard(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	if err := h.editGrant(ctx, card, in); err != nil {
		return nil, answerRefusal(err)
	}
	return h.getAddonInstall(ctx, &addonInstallInput{IID: in.IID})
}

// editGrant decides the edit by the grant the admin saw and writes it. The password is asked before
// the transaction, which hashing would hold open; what he confirmed is bound to that grant by its rev,
// under the lock as well (v3auth.ErrStale).
func (h *handlers) editGrant(ctx context.Context, card v3store.InstallCard, in *addonGrantEditInput) error {
	inst := card.Install
	switch {
	case inst.Grant == nil:
		return v3auth.ErrNotFound
	case inst.Grant.Rev != in.Body.Rev:
		return v3auth.ErrStale
	}
	edited, err := h.decideEdit(ctx, card, in)
	if err != nil || edited.Nothing() {
		return err
	}
	if edited.Widens {
		if err := h.mayRaise(inst); err != nil {
			return err
		}
		if err := h.confirmDanger(ctx, edited.Danger, in.Body.Password, in.Body.TOTP); err != nil {
			return err
		}
	}
	edited.Change.By = sessionOf(ctx).AdminID
	write := h.writeEdit
	if inst.Grant.HoldsBot() {
		write = h.writeHolderEdit
	}
	if err := write(ctx, inst.IID, edited); err != nil {
		return err
	}
	h.grantChanged()
	return nil
}

// grantChanged tells of a committed change of a grant outside the database: the host, which has the
// rev and the holder of the bot by it, and the addon.
func (h *handlers) grantChanged() {
	h.d.AddonGrants.AfterChange()
	h.tellAddons()
}

// decideEdit is the edit of the request by the rules of the grant.
func (h *handlers) decideEdit(ctx context.Context, card v3store.InstallCard, in *addonGrantEditInput) (v3auth.EditedGrant, error) {
	until, err := h.d.AddonGrants.DevModeUntil(ctx, h.d.Store.Q, sessionOf(ctx).AdminID)
	if err != nil {
		return v3auth.EditedGrant{}, err
	}
	terms, err := currentTerms(card, until)
	if err != nil {
		return v3auth.EditedGrant{}, err
	}
	edit := v3auth.GrantEdit{Take: in.Body.Take, ContactsWindowDays: in.Body.ContactsWindowDays, Scopes: make(map[string]v3auth.ScopeEdit, len(in.Body.Scopes))}
	lists := false
	for scope, e := range in.Body.Scopes {
		edit.Scopes[scope] = scopeEdit(e)
		lists = lists || len(e.Lists) > 0
	}
	var tariffs []int64
	if lists {
		if tariffs, err = h.tariffsToGive(ctx); err != nil {
			return v3auth.EditedGrant{}, err
		}
	}
	return terms.Edit(edit, tariffs)
}

func scopeEdit(e AddonScopeEdit) v3auth.ScopeEdit {
	out := v3auth.ScopeEdit{Objects: spec.Selector(e.Objects), Segment: e.Segment, Limits: e.Limits, Lists: e.Lists, Ranges: e.Ranges}
	if e.Fields != nil {
		out.Fields = make([]spec.FieldClass, len(e.Fields))
		for i, class := range e.Fields {
			out.Fields[i] = spec.FieldClass(class)
		}
	}
	return out
}

// tariffsToGive are the tariffs a subscription can be created on now: those the admin may let an
// addon create on (§4.8).
func (h *handlers) tariffsToGive(ctx context.Context) ([]int64, error) {
	tariffs, err := h.d.Store.Q.ListTariffs(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, t := range tariffs {
		if t.Archived == 0 {
			ids = append(ids, t.ID)
		}
	}
	return ids, nil
}

// mayRaise refuses to give anything to an installation that cannot keep it.
func (h *handlers) mayRaise(inst v3auth.Install) error {
	if err := h.addonsV3Here(); err != nil {
		return err
	}
	return h.raisable(inst)
}

// raisable refuses for a grant that keeps nothing it is given: one whose developer mode ended, and one
// an approved update is about to replace (v3auth.GrantRecord.Waits).
func (h *handlers) raisable(inst v3auth.Install) error {
	switch {
	case inst.Grant.DevEnded(h.d.Now()):
		return &v3auth.SuspendedError{Reason: v3auth.SuspendDevMode}
	case inst.Next.Waits():
		return v3auth.ErrUpdateWaits
	}
	return nil
}

// writeEdit writes the edit in one transaction.
func (h *handlers) writeEdit(ctx context.Context, iid string, edited v3auth.EditedGrant) error {
	return h.d.Store.Tx(ctx, func(q *db.Queries) error { return h.applyEdit(ctx, q, iid, edited) })
}

// writeHolderEdit is writeEdit of an installation that holds the bot: one left without bot:holder loses the
// bot in the same transaction.
func (h *handlers) writeHolderEdit(ctx context.Context, iid string, edited v3auth.EditedGrant) error {
	if h.d.BotHolder == nil {
		return h.writeEdit(ctx, iid, edited)
	}
	var from string
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		if err := h.applyEdit(ctx, q, iid, edited); err != nil {
			return err
		}
		var err error
		from, _, err = h.d.BotHolder.SettleIn(ctx, q, h.d.AddonGrants, edited.Change.By)
		return err
	})
	if err != nil {
		return err
	}
	h.botMoved(context.WithoutCancel(ctx), from)
	return nil
}

// applyEdit writes the edit in q. An update approved since the admin's look changes nothing of the grant in
// force, so whether one waits is looked at anew.
func (h *handlers) applyEdit(ctx context.Context, q *db.Queries, iid string, edited v3auth.EditedGrant) error {
	if !edited.Widens {
		_, err := h.d.AddonGrants.Narrow(ctx, q, iid, edited.Change)
		return err
	}
	now, err := h.d.AddonGrants.Card(ctx, q, iid)
	if err == nil && now.Install.Next.Waits() {
		err = v3auth.ErrUpdateWaits
	}
	if err != nil {
		return err
	}
	_, err = h.d.AddonGrants.Raise(ctx, q, iid, edited.Change)
	return err
}
