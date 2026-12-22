package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// What the admin does with a whole installation (spec §4.9, §9.4, §11.4). A suspension, the emergency
// stop among them, a stop and a removal end what the addon may do in the transaction that makes them:
// the host is asked to stop the container after it, and when it does not tell that it has, that is a
// warning, as nothing of the addon opens anything by then. A start asks the host after its
// transaction too, and one the host does not take is undone.

type addonSuspendInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Reason string `json:"reason,omitempty" enum:"admin,emergency_stop" default:"admin" doc:"admin — приостановить; emergency_stop — аварийный стоп: то же самое, и повтор снова просит сервер остановить аддон"`
	}
}

type addonResumeInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Password string `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если уровень прав — crit (requires_reauth в карточке)"`
		TOTP     string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
}

// AddonActionResult is what became of an installation.
type AddonActionResult struct {
	State       string   `json:"state" enum:"pending_consent,installing,running,suspended,stopped,crashloop,revoked,outdated,removed"`
	StateReason string   `json:"state_reason,omitempty"`
	Warnings    []string `json:"warnings" enum:"host_not_stopped,bot_holder,payment_adapter" doc:"host_not_stopped — сервер не подтвердил, что остановил аддон: права у него уже отобраны, но процесс может ещё работать; bot_holder — аддон держал бота, и бот молчит, пока он не работает; payment_adapter — аддон принимал оплату, и его способ оплаты пока недоступен"`
}

type addonActionOutput struct{ Body AddonActionResult }

// The warnings of AddonActionResult.
const (
	warnHostNotStopped = "host_not_stopped"
	warnBotHolder      = "bot_holder"
	warnPayment        = "payment_adapter"
)

func (h *handlers) registerAddonActions() {
	op := sessionOps(tagAddonsV3)
	post := func(id, action, summary, description string) huma.Operation {
		o := op(id, http.MethodPost, addonInstallPath+"/"+action, summary, 0)
		o.Description = description
		return o
	}
	huma.Register(h.api, post("suspend-addon-install", "suspend", "Приостановить аддон или остановить аварийно",
		"Права, токены и взаимодействия аддона гаснут сразу, следующий его запрос получает 401. Сервер останавливает контейнер вне общей очереди; ответ ждёт его до 10 секунд, "+
			"а если он не ответил, приходит предупреждение, а не отказ. Данные целы. Вернуть может только админ."), h.suspendAddonInstall)
	huma.Register(h.api, post("resume-addon-install", "resume", "Вернуть приостановленный аддон",
		"Возвращает приостановленное админом и аварийным стопом. Отозванную версию — 409 `addon_revoked` — и версию ниже безопасной — 409 `version_unsafe` — возвращает только обновление, "+
			"с отозванным ключом издателя — 409 `publisher_revoked` — аддон можно только удалить, права режима разработчика — 409 `grant_suspended` — вернёт новое одобрение. "+
			"Права уровня `crit` возвращаются с паролем и кодом 2FA. Аддон, который админ остановил раньше, остаётся остановленным."), h.resumeAddonInstall)
	huma.Register(h.api, post("stop-addon-install", "stop", "Остановить аддон",
		"Права остаются, токены гаснут. Аддону дают до 10 секунд, чтобы закончить начатое. Запустить его снова можно без нового согласия."), h.stopAddonInstall)
	huma.Register(h.api, post("start-addon-install", "start", "Запустить остановленный аддон",
		"Запускает с теми правами, что есть, а если одобрено обновление — его версию. Не принял сервер — 409 `host_outdated` или 500 `host_failed`, и аддон остаётся остановленным."), h.startAddonInstall)
	huma.Register(h.api, post("remove-addon-install", "remove", "Удалить аддон",
		"Права, секреты, настройки и журнал ключей идемпотентности стираются сразу. Хранилище (KV) ждёт 30 дней: его вернёт повторная установка того же аддона с тем же ключом издателя."), h.removeAddonInstall)
}

func (h *handlers) suspendAddonInstall(ctx context.Context, in *addonSuspendInput) (*addonActionOutput, error) {
	if err := requireOwner(ctx, "reason"); err != nil {
		return nil, err
	}
	reason := v3auth.SuspendReason(in.Body.Reason)
	return h.haltAddon(ctx, in.IID, func(q *db.Queries, by int64) (func(context.Context) error, error) {
		done, err := h.d.AddonGrants.Suspend(ctx, q, in.IID, reason, by)
		if reason == v3auth.SuspendEmergencyStop {
			// Pressed again it changes nothing, and is to ask the host again all the same.
			return func(ctx context.Context) error { return h.d.AddonGrants.AfterStop(ctx, in.IID) }, err
		}
		return func(ctx context.Context) error { return h.d.AddonGrants.AfterSuspend(ctx, in.IID, done) }, err
	})
}

func (h *handlers) stopAddonInstall(ctx context.Context, in *addonInstallInput) (*addonActionOutput, error) {
	if err := requireOwner(ctx, "iid"); err != nil {
		return nil, err
	}
	return h.endAddon(ctx, in.IID, inbox.StopAdmin, h.d.AddonGrants.Stop)
}

func (h *handlers) removeAddonInstall(ctx context.Context, in *addonInstallInput) (*addonActionOutput, error) {
	if err := requireOwner(ctx, "iid"); err != nil {
		return nil, err
	}
	return h.endAddon(ctx, in.IID, inbox.StopRemove, h.d.AddonGrants.Remove)
}

// endTimeout bounds a stop or a removal: ten seconds for the addon, ten for the host and the
// transaction between them.
const endTimeout = 30 * time.Second

// endAddon ends an installation by change, a stop or a removal, once the addon had its time to finish
// what it has in hand: after the change it takes no item. An addon told to stop exits, so what began
// goes on to its end whether the admin still waits or not.
func (h *handlers) endAddon(ctx context.Context, iid string, reason inbox.StopReason,
	change func(ctx context.Context, q *db.Queries, iid string, by int64) (int64, error)) (*addonActionOutput, error) {
	if _, err := h.addonCard(ctx, iid); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if control := h.d.AddonInstalls.Control; control != nil {
		// An addon that does not agree, or takes no work at all, keeps nobody from stopping it.
		if err := control.Stop(ctx, iid, reason); err != nil {
			h.d.Log.Debug("the addon did not agree to stop", "addon", iid, "err", err)
		}
	}
	return h.haltAddon(ctx, iid, func(q *db.Queries, by int64) (func(context.Context) error, error) {
		_, err := change(ctx, q, iid, by)
		return func(ctx context.Context) error { return h.d.AddonGrants.AfterStop(ctx, iid) }, err
	})
}

// haltAddon ends what the installation may do by change, in one transaction, and then has the rest of
// the panel and the host follow by what change gives (v3store.Grants.AfterSuspend, AfterStop).
func (h *handlers) haltAddon(ctx context.Context, iid string,
	change func(q *db.Queries, by int64) (after func(context.Context) error, err error)) (*addonActionOutput, error) {
	var was v3store.InstallCard
	var after func(context.Context) error
	out := &addonActionOutput{}
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		if was, err = h.d.AddonGrants.Card(ctx, q, iid); err != nil {
			return err
		}
		if after, err = change(q, sessionOf(ctx).AdminID); err != nil {
			return err
		}
		out.Body, err = h.addonResult(ctx, q, iid)
		return err
	})
	if err != nil {
		return nil, answerRefusal(err)
	}
	if err := after(ctx); err != nil {
		h.d.Log.Warn("an addon stopped by the admin may still run", "addon", iid, "err", err)
		out.Body.Warnings = append(out.Body.Warnings, warnHostNotStopped)
	}
	out.Body.Warnings = append(out.Body.Warnings, h.roleWarnings(was)...)
	return out, nil
}

// addonResult is the state of an installation as q sees it, removed for one that is gone from the
// cards.
func (h *handlers) addonResult(ctx context.Context, q *db.Queries, iid string) (AddonActionResult, error) {
	card, err := h.d.AddonGrants.Card(ctx, q, iid)
	if errors.Is(err, v3auth.ErrNotFound) {
		return AddonActionResult{State: string(v3auth.InstallRemoved), Warnings: []string{}}, nil
	}
	return AddonActionResult{State: string(card.Install.State), StateReason: card.Install.StateReason, Warnings: []string{}}, err
}

// roleWarnings tell what of the panel goes with an installation that no longer runs (§4.9).
func (h *handlers) roleWarnings(card v3store.InstallCard) []string {
	var warnings []string
	if holdsBot(card.Install) {
		warnings = append(warnings, warnBotHolder)
	}
	terms, err := currentTerms(card, time.Time{})
	switch {
	case err != nil: // the change stands, and is not to look failed for this
		h.d.Log.Error("what an addon contributes is not known", "addon", card.Install.IID, "err", err)
	case terms != nil && terms.Contributes(paymentPath):
		warnings = append(warnings, warnPayment)
	}
	return warnings
}

func (h *handlers) resumeAddonInstall(ctx context.Context, in *addonResumeInput) (*addonActionOutput, error) {
	if err := h.mayRunAddon(ctx, "password"); err != nil {
		return nil, err
	}
	card, err := h.addonCard(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	danger, err := h.resumeDanger(card)
	if err != nil {
		return nil, answerRefusal(err)
	}
	if err := h.confirmDanger(ctx, danger, in.Body.Password, in.Body.TOTP); err != nil {
		return nil, err
	}
	return h.runAddon(ctx, in.IID, h.d.AddonGrants.UndoResume, func(q *db.Queries, was v3auth.Install) (*v3auth.HostApply, error) {
		if !sameGrants(card.Install, was) { // the level confirmed above was that of other grants
			return nil, v3auth.ErrStale
		}
		return h.d.AddonGrants.Resume(ctx, q, in.IID, sessionOf(ctx).AdminID)
	})
}

// confirmDanger asks the admin's password, and the code of 2FA when it is on, for what is of the level
// crit (Р10).
func (h *handlers) confirmDanger(ctx context.Context, danger spec.Danger, password, code string) error {
	if danger < spec.DangerCrit {
		return nil
	}
	admin, err := h.d.Store.Q.GetAdmin(ctx, sessionOf(ctx).AdminID)
	if err != nil {
		return err
	}
	return h.reauth(ctx, admin, password, strings.TrimSpace(code))
}

func (h *handlers) startAddonInstall(ctx context.Context, in *addonInstallInput) (*addonActionOutput, error) {
	if err := h.mayRunAddon(ctx, "iid"); err != nil {
		return nil, err
	}
	return h.runAddon(ctx, in.IID, h.d.AddonGrants.UndoStart, func(q *db.Queries, _ v3auth.Install) (*v3auth.HostApply, error) {
		apply, err := h.d.AddonGrants.Start(ctx, q, in.IID, sessionOf(ctx).AdminID)
		return &apply, err
	})
}

// mayRunAddon refuses whoever is not the admin, and a panel with nothing to run an addon by.
func (h *handlers) mayRunAddon(ctx context.Context, field string) error {
	if err := requireOwner(ctx, field); err != nil {
		return err
	}
	if err := h.addonsV3Here(); err != nil {
		return err
	}
	if h.d.AddonInstalls.Host == nil {
		return answerRefusal(v3auth.ErrHostOutdated)
	}
	return nil
}

// resumeDanger is the level the admin confirms to resume the installation (Р10): that of each slot
// the resume makes active, crit where it cannot be told. What he does not resume himself is refused
// before his password is asked.
func (h *handlers) resumeDanger(card v3store.InstallCard) (spec.Danger, error) {
	inst := card.Install
	if inst.Grant == nil {
		return 0, v3auth.ErrNotFound
	}
	if err := inst.Grant.CheckResume(inst.State, h.d.Now()); err != nil {
		return 0, err
	}
	terms, err := currentTerms(card, time.Time{})
	if err != nil {
		return 0, err
	}
	danger := terms.Danger()
	if inst.Next == nil || inst.Next.State != v3auth.GrantSuspended || !inst.Next.Reason.Resumable() {
		return danger, nil
	}
	next, err := nextTerms(card, time.Time{})
	if err != nil {
		return 0, err
	}
	return max(danger, next.Danger()), nil
}

// sameGrants: a and b, two looks at one installation, have the same slots.
func sameGrants(a, b v3auth.Install) bool {
	same := func(a, b *v3auth.GrantRecord) bool {
		return a == nil && b == nil || a != nil && b != nil && a.Rev == b.Rev && a.ManifestSHA256 == b.ManifestSHA256
	}
	return same(a.Grant, b.Grant) && same(a.Next, b.Next)
}

// undoTimeout bounds the undoing of a start the host did not take, which goes on without the admin's
// request.
const undoTimeout = 10 * time.Second

// runAddon brings an installation back by change, in one transaction, and asks the host to run the
// build it gives, if any. A start the host did not take is undone by undo and refused; one that went
// through all the same, as by a handshake that came meanwhile, stands.
func (h *handlers) runAddon(ctx context.Context, iid string, undo func(ctx context.Context, q *db.Queries, was v3auth.Install, by int64) (bool, error),
	change func(q *db.Queries, was v3auth.Install) (*v3auth.HostApply, error)) (*addonActionOutput, error) {
	var was v3store.InstallCard
	var apply *v3auth.HostApply
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		if was, err = h.d.AddonGrants.Card(ctx, q, iid); err != nil {
			return err
		}
		apply, err = change(q, was.Install)
		return err
	})
	if err != nil {
		return nil, answerRefusal(err)
	}
	if apply != nil {
		if err := h.d.AddonInstalls.Host.Apply(ctx, *apply); err != nil {
			if err := h.undoRun(ctx, was.Install, err, undo); err != nil {
				return nil, err
			}
		}
	}
	result, err := h.addonResult(context.WithoutCancel(ctx), h.d.Store.Q, iid)
	return &addonActionOutput{Body: result}, err
}

// undoRun undoes the start of was that the host did not take for refused, and gives what the admin is
// told: nil when the start went through all the same.
func (h *handlers) undoRun(ctx context.Context, was v3auth.Install, refused error,
	undo func(ctx context.Context, q *db.Queries, was v3auth.Install, by int64) (bool, error)) error {
	by := sessionOf(ctx).AdminID
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
	defer cancel()
	var undone bool
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		undone, err = undo(ctx, q, was, by)
		return err
	})
	if err != nil {
		return errors.Join(refused, err)
	}
	if !undone {
		return nil
	}
	if err := h.d.AddonInstalls.Host.Retract(ctx, was.IID); err != nil {
		h.d.Log.Warn("the host is not told that a start of an addon was undone", "addon", was.IID, "err", err)
	}
	if errors.Is(refused, v3auth.ErrHostOutdated) {
		return answerRefusal(refused)
	}
	h.d.Log.Error("the host did not take the request to run an addon", "addon", was.IID, "err", refused)
	return huma.Error500InternalServerError("host_failed")
}
