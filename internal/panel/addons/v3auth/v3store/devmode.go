package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// auditAdmin is the target_type of the lines of an admin's developer mode: the admin by his login,
// as in the lines of his sign-ins.
const auditAdmin = "admin"

// EndedDevGrant is an installation a slot of whose grant the end of a developer mode suspended
// (§2.8). InForce: the build that runs is among them, so the installation went to suspended and
// its tokens are gone; otherwise it was the approved update's alone, and the build that runs keeps
// its own grant.
type EndedDevGrant struct {
	IID     string
	InForce bool
}

// DevModeUntil is when the developer mode of admin ends (§2.8), the zero time while it is off. A
// mode past its end is off, whether the housekeeping has deleted it yet or not.
func (s *Grants) DevModeUntil(ctx context.Context, q *db.Queries, admin int64) (time.Time, error) {
	until, err := q.GetAddonDevModeUntil(ctx, db.GetAddonDevModeUntilParams{AdminID: admin, Now: s.now().Unix()})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("v3store: the developer mode of admin %d: %w", admin, err)
	}
	return time.Unix(until, 0), nil
}

// inDevMode is the end of the developer mode an admin approves a grant in, which the grant takes
// for its own (dev_until): v3auth.ErrDevModeOff while the mode is off. It is read in the
// approval's transaction q, a serializable one (store.Tx) as the mode's end is, so of an approval
// and an end at once one runs again and sees the other.
func (s *Grants) inDevMode(ctx context.Context, q *db.Queries, by int64) (time.Time, error) {
	until, err := s.DevModeUntil(ctx, q, by)
	if err == nil && until.IsZero() {
		return time.Time{}, v3auth.ErrDevModeOff
	}
	return until, err
}

// TurnOnDevMode turns the developer mode of on.Admin on for v3auth.DevModeTerm, or extends it that
// long from now, and gives its end (§2.8). The caller asked for the password and a code of 2FA; an
// admin without 2FA is refused with v3auth.ErrNoTOTP, as q sees him. The grants the admin approved
// in the mode that still work take the new end; one the mode's end suspended comes back with a new
// approval alone.
func (s *Grants) TurnOnDevMode(ctx context.Context, q *db.Queries, on v3auth.DevModeChange) (time.Time, error) {
	now := s.now()
	until := now.Add(v3auth.DevModeTerm)
	was, err := s.DevModeUntil(ctx, q, on.Admin)
	if err != nil {
		return time.Time{}, err
	}
	written, err := q.PutAddonDevMode(ctx, db.PutAddonDevModeParams{AdminID: on.Admin, Now: now.Unix(), Until: until.Unix()})
	switch {
	case err != nil:
		return time.Time{}, fmt.Errorf("v3store: turn on the developer mode of admin %d: %w", on.Admin, err)
	case written == 0:
		return time.Time{}, v3auth.ErrNoTOTP
	}
	if _, err := lockDevInstalls(ctx, q, nullID(on.Admin), sql.NullInt64{}); err != nil {
		return time.Time{}, err
	}
	extended, err := q.ExtendAddonDevGrants(ctx, db.ExtendAddonDevGrantsParams{Admin: on.Admin, Now: now.Unix(), Until: until.Unix()})
	if err != nil {
		return time.Time{}, fmt.Errorf("v3store: extend the grants of the developer mode of admin %d: %w", on.Admin, err)
	}
	action := "addon.dev_mode_on"
	if !was.IsZero() {
		action = "addon.dev_mode_extended"
	}
	details := map[string]any{"until": until.Unix(), "grants": extended}
	return time.Unix(until.Unix(), 0), writeModeLine(ctx, q, now, on, action, details)
}

// TurnOffDevMode ends the developer mode of off.Admin at once and suspends for dev_mode the grants
// approved in it, in the caller's transaction q (§2.8): his own word, or the end of his 2FA. A mode
// that is off already, with no grant left of it, changes nothing and writes no line. The caller
// runs AfterDevModeEnd once q commits.
func (s *Grants) TurnOffDevMode(ctx context.Context, q *db.Queries, off v3auth.DevModeChange) ([]EndedDevGrant, error) {
	deleted, err := q.DeleteAddonDevMode(ctx, off.Admin)
	if err != nil {
		return nil, fmt.Errorf("v3store: turn off the developer mode of admin %d: %w", off.Admin, err)
	}
	now := s.now()
	ended, tokens, err := s.endDevGrants(ctx, q, nullID(off.Admin), sql.NullInt64{}, off.By, now)
	if err != nil {
		return nil, err
	}
	if deleted == 0 && len(ended) == 0 {
		return nil, nil
	}
	details := endedDetails(ended, tokens)
	if off.TOTPOff {
		details["totp_off"] = true
	}
	return ended, writeModeLine(ctx, q, now, off, "addon.dev_mode_off", details)
}

// ExpireDevModes is the housekeeping's part of the developer modes (§2.8): it deletes those over
// by now and suspends for dev_mode, by the panel, the grants past their dev_until, which refuse
// since then as it is (v3auth.GrantRecord.DevOver). A round that finds none writes nothing. The
// caller runs AfterDevModeEnd once q commits.
func (s *Grants) ExpireDevModes(ctx context.Context, q *db.Queries) ([]EndedDevGrant, error) {
	now := s.now()
	logins, err := q.PruneAddonDevModes(ctx, now.Unix())
	if err != nil {
		return nil, fmt.Errorf("v3store: the developer modes over: %w", err)
	}
	ended, tokens, err := s.endDevGrants(ctx, q, sql.NullInt64{}, sql.NullInt64{Int64: now.Unix(), Valid: true}, 0, now)
	if err != nil {
		return nil, err
	}
	if len(logins) == 0 && len(ended) == 0 {
		return nil, nil
	}
	details := endedDetails(ended, tokens)
	details["admins"] = logins
	return ended, writeModeLine(ctx, q, now, v3auth.DevModeChange{}, "addon.dev_mode_over", details)
}

// endDevGrants suspends for dev_mode, by the admin by, the slots approved in the developer mode of
// admin or in one over by over, whichever is given, and gives the installations with one and the
// tokens dropped. It is one statement for them all, after the lock of their rows: the rules are
// those of Suspend, for the slots of the mode alone.
func (s *Grants) endDevGrants(ctx context.Context, q *db.Queries, admin, over sql.NullInt64, by int64, now time.Time) ([]EndedDevGrant, int64, error) {
	locked, err := lockDevInstalls(ctx, q, admin, over)
	if err != nil || len(locked) == 0 {
		return nil, 0, err
	}
	rows, err := q.EndAddonDevGrants(ctx, db.EndAddonDevGrantsParams{Admin: admin, Over: over, At: now.Unix(), SuspendedBy: nullID(by),
		Replaces: reasonNames(v3auth.SuspendDevMode.Replaces())})
	if err != nil {
		return nil, 0, fmt.Errorf("v3store: suspend the grants of an ended developer mode: %w", err)
	}
	var tokens int64
	ended := make([]EndedDevGrant, len(rows))
	for i, row := range rows {
		ended[i] = EndedDevGrant{IID: row.Iid, InForce: row.InForce}
		tokens += row.Tokens
	}
	return ended, tokens, nil
}

// lockDevInstalls locks the rows of the installations with a slot approved in the developer mode
// of admin or in one over by over, in the order of their iid.
func lockDevInstalls(ctx context.Context, q *db.Queries, admin, over sql.NullInt64) ([]string, error) {
	locked, err := q.LockAddonDevInstalls(ctx, db.LockAddonDevInstallsParams{Admin: admin, Over: over})
	if err != nil {
		return nil, fmt.Errorf("v3store: lock the installations of a developer mode: %w", err)
	}
	return locked, nil
}

// AfterDevModeEnd runs AfterSuspend for each installation of ended, once the transaction that ended
// the mode committed: all at once, as the host may take seconds to stop one. One whose update alone is
// suspended goes on, and the host gives the update up. It gives the installations it did not tell of
// or that did not stop, by iid, with the errors: their grants are suspended all the same, and the
// caller tells the admin.
func (s *Grants) AfterDevModeEnd(ctx context.Context, ended []EndedDevGrant) ([]string, error) {
	errs := make([]error, len(ended))
	var wg sync.WaitGroup
	for i, e := range ended {
		wg.Go(func() { errs[i] = s.AfterSuspend(ctx, e.IID, v3auth.Suspension{Changed: true, InForce: e.InForce}) })
	}
	wg.Wait()
	var failed []string
	for i, err := range errs {
		if err != nil {
			failed = append(failed, ended[i].IID)
		}
	}
	slices.Sort(failed)
	return failed, errors.Join(errs...)
}

// endedDetails are the details of the line of a mode's end: the installations it suspended and
// the tokens it dropped.
func endedDetails(ended []EndedDevGrant, tokens int64) map[string]any {
	iids := make([]string, len(ended))
	for i, e := range ended {
		iids[i] = e.IID
	}
	return map[string]any{"suspended": iids, "tokens": tokens}
}

// writeModeLine writes the line of a turn of a developer mode in its own transaction q (§6.9). The
// housekeeping's is of no one admin.
func writeModeLine(ctx context.Context, q *db.Queries, now time.Time, c v3auth.DevModeChange, action string, details map[string]any) error {
	line := audit.Entry{AdminID: c.By, Action: action, IP: c.IP, Details: details}
	if c.Login != "" {
		line.TargetType, line.TargetID = auditAdmin, c.Login
	}
	if err := audit.Write(ctx, q, now, line); err != nil {
		return fmt.Errorf("v3store: audit %s: %w", action, err)
	}
	return nil
}
