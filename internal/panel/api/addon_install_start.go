package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// What brings an installation back (spec §4.9, §11.4, §11.5): a resume of what the admin suspended, and
// a start of what he stopped or the host did after its restarts. The host is asked to run the build
// after the transaction, so a start it does not take is undone by a transaction of its own.

type addonResumeInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Password string `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если уровень прав — crit (requires_reauth в карточке)"`
		TOTP     string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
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
	var tookBot bool // by this start, which gives it back when the host does not take it
	undo := func(ctx context.Context, q *db.Queries, was v3auth.Install, by int64) (bool, error) {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return false, err
		}
		undone, err := h.d.AddonGrants.UndoStart(ctx, q, was, by)
		if err != nil || !undone || !tookBot {
			return undone, err
		}
		return true, h.d.BotHolder.Release(ctx, q, was.IID)
	}
	return h.runAddon(ctx, in.IID, undo, func(q *db.Queries, was v3auth.Install) (*v3auth.HostApply, error) {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return nil, err
		}
		by := sessionOf(ctx).AdminID
		apply, err := h.d.AddonGrants.Start(ctx, q, in.IID, by)
		if err == nil {
			tookBot, err = h.d.BotHolder.Reclaim(ctx, q, was, by)
		}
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
		h.settleBot(ctx)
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
