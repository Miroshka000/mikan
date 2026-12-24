package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// What the admin does with a whole installation (spec §4.9, §9.4, §11.4). A suspension, the emergency
// stop among them, a stop and a removal end what the addon may do in the transaction that makes them:
// the host is asked to stop the container after it, and when it does not tell that it has, that is a
// warning, as nothing of the addon opens anything by then. What brings an installation back is in
// addon_install_start.go.

type addonSuspendInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Reason string `json:"reason,omitempty" enum:"admin,emergency_stop" default:"admin" doc:"admin — приостановить; emergency_stop — аварийный стоп: то же самое, и повтор снова просит сервер остановить аддон"`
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
		"Права, секреты, настройки и журнал ключей идемпотентности стираются сразу. Хранилище (KV) ждёт 30 дней: его вернёт повторная установка того же аддона с тем же ключом издателя. Аддон v1 или v2 удаляется так же, вместе с настройками и ключами провайдера; пока панель не проверила его данные, — 409 `migration_pending` с `Retry-After`."), h.removeAddonInstall)
}

func (h *handlers) suspendAddonInstall(ctx context.Context, in *addonSuspendInput) (*addonActionOutput, error) {
	if err := requireOwner(ctx, "reason"); err != nil {
		return nil, err
	}
	reason := v3auth.SuspendReason(in.Body.Reason)
	return h.haltAddon(ctx, in.IID, func(ctx context.Context, q *db.Queries, by int64) (func(context.Context) error, error) {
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
	return h.endAddon(ctx, in.IID, inbox.StopAdmin, false, h.d.AddonGrants.Stop)
}

func (h *handlers) removeAddonInstall(ctx context.Context, in *addonInstallInput) (*addonActionOutput, error) {
	if err := requireOwner(ctx, "iid"); err != nil {
		return nil, err
	}
	if unmoved, err := h.isUnmoved(ctx, in.IID); err != nil {
		return nil, err
	} else if unmoved {
		return h.removeUnmoved(ctx, in.IID)
	}
	return h.endAddon(ctx, in.IID, inbox.StopRemove, true, h.d.AddonGrants.Remove)
}

// endAddon ends an installation by change, a stop or a removal, once the addon had its time to finish
// what it has in hand: after the change it takes no item. An addon told to stop exits, so what began
// goes on to its end whether the admin still waits or not. The bot it held goes to the official one.
func (h *handlers) endAddon(ctx context.Context, iid string, reason inbox.StopReason, removed bool,
	change func(ctx context.Context, q *db.Queries, iid string, by int64) (int64, error)) (*addonActionOutput, error) {
	if _, err := h.addonCard(ctx, iid); err != nil {
		return nil, err
	}
	if control := h.d.AddonInstalls.Control; control != nil {
		// An addon that does not agree, or takes no work at all, keeps nobody from stopping it.
		if err := control.Stop(context.WithoutCancel(ctx), iid, reason); err != nil {
			h.d.Log.Debug("the addon did not agree to stop", "addon", iid, "err", err)
		}
	}
	return h.haltAddon(ctx, iid, func(ctx context.Context, q *db.Queries, by int64) (func(context.Context) error, error) {
		from, err := h.giveUpBot(ctx, q, iid, removed, by, func() error {
			_, err := change(ctx, q, iid, by)
			return err
		})
		return func(ctx context.Context) error {
			if from == "" {
				return h.d.AddonGrants.AfterStop(ctx, iid)
			}
			// Telegram and the host are not waited for one after the other: the next holder may be up and set
			// its commands before the host has stopped this one, and they are not the ones to take off.
			var moved sync.WaitGroup
			moved.Go(func() { h.botMoved(ctx, from) })
			stopErr := h.d.AddonGrants.AfterStop(ctx, iid)
			moved.Wait()
			h.grantChanged() // the official bot may have the bot again
			return stopErr
		}, err
	})
}

// haltTimeout bounds the transaction of a change that goes on without the admin's request.
const haltTimeout = 10 * time.Second

// haltAddon ends what the installation may do by change, in one transaction, and then has the rest of
// the panel and the host follow by what change gives (v3store.Grants.AfterSuspend, AfterStop). It goes
// on to its end when the admin's connection is gone: a stop he asked for is not lost with it.
func (h *handlers) haltAddon(ctx context.Context, iid string,
	change func(ctx context.Context, q *db.Queries, by int64) (after func(context.Context) error, err error)) (*addonActionOutput, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), haltTimeout)
	defer cancel()
	var was v3store.InstallCard
	var after func(context.Context) error
	out := &addonActionOutput{}
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		if was, err = h.d.AddonGrants.Card(ctx, q, iid); err != nil {
			return err
		}
		if after, err = change(ctx, q, sessionOf(ctx).AdminID); err != nil {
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
