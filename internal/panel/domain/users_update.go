package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// How a user changes (Users.Update): a patch of its fields, its term and where it is listed,
// checked and written on one transaction.

// Patch is a partial update; nil fields are left unchanged. ClearX removes a limit.
type Patch struct {
	Name, Contact, Note *string
	Tags                *[]string
	Disabled            *bool
	TrafficLimit        *int64
	ClearTrafficLimit   bool
	DeviceLimit         *int64
	ClearDeviceLimit    bool
	IPLimit             *int64 // concurrent IPs in bound mode
	ClearIPLimit        bool
	SpeedLimit          *int64 // Mbit/s each way
	ClearSpeedLimit     bool
	FUP                 *UserFUPConfig
	Boost               *UserBoostConfig
	ExpiresAt           *time.Time
	ClearExpiry         bool
	BillingDay          *int64 // 1–31: terms end on that day of the month
	ClearBillingDay     bool
	Inbounds            *[]int64 // empty slice = all inbounds
	TariffID            *int64   // applies the tariff's limits and restarts the term from now
	ClearTariff         bool     // detaches the tariff, keeping current limits and expiry
	// Hidden takes the user off the admin's list (or back on it). It changes nothing else:
	// the subscription, the billing and the nodes see the same user.
	Hidden *bool
	// DeviceMode changes how the device limit counts (DeviceModeBound, DeviceModeOnline);
	// a tariff in the same patch sets it first, and this one wins.
	DeviceMode *string
	// ResetStrategy is when the user's traffic is reset (ValidResetStrategy): the main traffic
	// and the groups with a limit of their own. It is the user's own until a tariff is taken
	// again (a renewal, a change of tariff, ApplyTariffLimits), which brings the tariff's; a
	// tariff in the same patch sets it first, and this one wins. The period that began stays,
	// so one already over by the new rule is reset by the next scheduled check.
	ResetStrategy *string
	// FolderID puts the user into a folder; ClearFolder takes the user out of theirs.
	FolderID    *int64
	ClearFolder bool
	// GroupID puts the user into a group of its own; ClearGroup takes it out of its own, back
	// to its tariff's (GroupOf). The group decides what the user may connect to (UserServers).
	GroupID    *int64
	ClearGroup bool
	// Extend adds a term to the expiry the transaction reads, so a payment that lands
	// meanwhile is not overwritten by an absolute date worked out before it.
	Extend *Extension
	// CustomFields are values of the admin's own fields, checked by the caller.
	CustomFields *[]FieldChange
	// StartsOnConnect true makes the term wait for the first connection (starts.go): only
	// a subscription that never connected and whose term is still ahead; false starts a
	// waiting term now. An end given by hand (ExpiresAt, ClearExpiry) ends a wait too and
	// stands as given; an extension adds to what waits.
	StartsOnConnect *bool
}

// Extension adds time to the current expiry, or to now when the term already ended. Days
// adds that many; Months goes to the n-th billing day, or without one to the same day of
// the month (see AddMonths); Period is one paid period: a month up to the billing day, or
// 30 days without one. It also turns the user on.
type Extension struct {
	Days   int64
	Months int
	Period bool
}

// until is where the term ends after the extension, counted from the expiry exp.
func (e Extension) until(now time.Time, exp sql.NullInt64, billingDay sql.NullInt64) time.Time {
	base := now
	if exp.Valid {
		t := store.Time(exp.Int64)
		if t.After(now) {
			base = t
		}
	}
	var res time.Time
	switch {
	case e.Period && billingDay.Valid:
		res = AddMonths(base, 1, billingDay)
	case e.Period:
		res = base.Add(30 * 24 * time.Hour)
	case e.Months > 0:
		res = AddMonths(base, e.Months, billingDay)
	default:
		res = base.Add(time.Duration(e.Days) * 24 * time.Hour)
	}
	res = store.ClampTime(res)
	return res
}

func (s *Users) Update(ctx context.Context, id int64, p Patch) (db.User, error) {
	var out db.User
	err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		out, err = s.updateTold(ctx, q, id, p)
		return err
	})
	if err == nil {
		s.Changed()
	}
	return out, err
}

// updateTold is updateOn that tells the addons what changed (events.UserUpdated), for a change
// with no event of its own. The end of a wait has one (events.UserStarted), with the term.
func (s *Users) updateTold(ctx context.Context, q *db.Queries, id int64, p Patch) (db.User, error) {
	before, err := LookAtUsers(ctx, q, s.now(), []int64{id})
	if err != nil {
		return db.User{}, err
	}
	waited, err := Waiting(ctx, q, id)
	if err != nil {
		return db.User{}, err
	}
	out, err := s.updateOn(ctx, q, id, p)
	if err != nil {
		return out, err
	}
	var told []string
	if waited {
		if waits, err := Waiting(ctx, q, id); err != nil {
			return out, err
		} else if !waits {
			told = []string{changedExpiry}
		}
	}
	return out, before.Tell(ctx, q, action.By(ctx), told...)
}

// updateOn applies a patch on q's transaction; the caller tells the nodes and the addons.
func (s *Users) updateOn(ctx context.Context, q *db.Queries, id int64, p Patch) (db.User, error) {
	// The folder is locked before the user's row, as a deleted folder locks its own first
	// and then its users': the two never wait for each other in a circle. So is the group.
	if p.FolderID != nil {
		if err := LockFolder(ctx, q, *p.FolderID); err != nil {
			return db.User{}, err
		}
	}
	if p.GroupID != nil && !p.ClearGroup {
		if err := LockGroups(ctx, q, "group_id", *p.GroupID); err != nil {
			return db.User{}, err
		}
	}
	u, err := q.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.User{}, ErrNotFound
	}
	if err != nil {
		return db.User{}, err
	}
	now := s.now().Unix()
	par := UserParams(u, now)
	mode := u.DeviceMode
	var switchedTariff *db.Tariff
	if p.ClearTariff {
		par.TariffID = sql.NullInt64{}
	} else if p.TariffID != nil {
		t, err := patchTariff(ctx, q, u, *p.TariffID, now, &par)
		if err != nil {
			return db.User{}, err
		}
		mode = t.DeviceMode
		switchedTariff = &t
	}
	if mode, err = s.patchFields(&par, p, mode); err != nil {
		return db.User{}, err
	}
	out, err := q.UpdateUser(ctx, par)
	if err != nil {
		return out, err
	}
	if err := setDeviceMode(ctx, q, &out, mode, now); err != nil {
		return out, err
	}
	if switchedTariff != nil {
		trigger := BoostTriggerSwitch
		if u.TariffID.Valid && u.TariffID.Int64 == switchedTariff.ID {
			trigger = BoostTriggerRenew
		}
		if err := grantAutoBoostTx(ctx, q, out, DecodeTariffBoost(switchedTariff.Boost), trigger, time.Unix(now, 0)); err != nil {
			return out, err
		}
	}
	// Where the user is listed is not one of the fields above: it changes on its own
	// statements, and the row returned follows.
	if out, err = placeUser(ctx, q, id, out, p, now); err != nil {
		return out, err
	}
	if p.CustomFields != nil {
		if err := setUserFields(ctx, q, id, *p.CustomFields); err != nil {
			return out, err
		}
	}
	return s.waitOn(ctx, q, out, p)
}

// patchFields applies the patch's own fields to par in the order they are checked; mode is
// the device mode so far, and the one after comes back.
func (s *Users) patchFields(par *db.UpdateUserParams, p Patch, mode string) (string, error) {
	if err := patchTerms(par, p); err != nil {
		return "", err
	}
	if err := patchProfile(par, p); err != nil {
		return "", err
	}
	mode, err := patchLimits(par, p, mode)
	if err != nil {
		return "", err
	}
	if err := s.patchExpiry(par, p); err != nil {
		return "", err
	}
	patchInbounds(par, p)
	return mode, nil
}

// patchProfile applies the user's name, contact, note, labels and switch.
func patchProfile(par *db.UpdateUserParams, p Patch) error {
	var err error
	if p.Name != nil {
		// A rename changes only the name: the link, the slots and the keys stay.
		if par.Name, err = CleanUserName(*p.Name); err != nil {
			return err
		}
	}
	if p.Contact != nil {
		par.Contact = strings.TrimSpace(*p.Contact)
	}
	if p.Note != nil {
		par.Note = *p.Note
	}
	if p.Tags != nil {
		if par.Tags, err = EncodeTags(*p.Tags); err != nil {
			return err
		}
	}
	if p.Disabled != nil {
		par.Status = "active"
		if *p.Disabled {
			par.Status = "disabled"
		}
	}
	return nil
}

// patchExpiry applies an end given by hand, then an extension of the term, which turns the
// user on.
func (s *Users) patchExpiry(par *db.UpdateUserParams, p Patch) error {
	switch {
	case p.ClearExpiry:
		par.ExpiresAt = sql.NullInt64{}
	case p.ExpiresAt != nil:
		sec := store.ClampUnix(p.ExpiresAt.Unix())
		par.ExpiresAt = sql.NullInt64{Int64: sec, Valid: true}
	}
	if p.Extend != nil {
		if p.Extend.Days < 0 || p.Extend.Days > MaxExtendDays {
			return fieldErr("days", "bad_days")
		}
		res := p.Extend.until(s.now(), par.ExpiresAt, par.BillingDay)
		sec := store.ClampUnix(res.Unix())
		par.ExpiresAt = sql.NullInt64{Int64: sec, Valid: true}
		par.Status = "active"
	}
	return nil
}

// patchInbounds applies the inbounds the user may use; an empty list is all of them.
func patchInbounds(par *db.UpdateUserParams, p Patch) {
	if p.Inbounds == nil {
		return
	}
	if len(*p.Inbounds) == 0 {
		par.Inbounds = sql.NullString{}
		return
	}
	raw, _ := json.Marshal(*p.Inbounds)
	par.Inbounds = sql.NullString{String: string(raw), Valid: true}
}

// placeUser writes where user id is listed: hidden or not, its folder and its own group.
// out, the row just written, follows.
func placeUser(ctx context.Context, q *db.Queries, id int64, out db.User, p Patch, now int64) (db.User, error) {
	if p.Hidden != nil {
		out.Hidden = Flag(*p.Hidden)
		if err := q.SetUserHidden(ctx, db.SetUserHiddenParams{Hidden: out.Hidden, UpdatedAt: now, ID: id}); err != nil {
			return out, err
		}
	}
	if p.FolderID != nil || p.ClearFolder {
		out.FolderID = sql.NullInt64{}
		if p.FolderID != nil && !p.ClearFolder {
			out.FolderID = NullInt(p.FolderID)
		}
		if err := q.SetUserFolder(ctx, db.SetUserFolderParams{FolderID: out.FolderID, UpdatedAt: now, ID: id}); err != nil {
			return out, err
		}
	}
	if p.GroupID == nil && !p.ClearGroup {
		return out, nil
	}
	if p.GroupID != nil && !p.ClearGroup {
		return out, q.SetUserGroup(ctx, db.SetUserGroupParams{UserID: id, GroupID: *p.GroupID})
	}
	return out, q.ClearUserGroup(ctx, id)
}

// waitOn applies what p says of the wait for the first connection to out, just written on
// q's transaction, and returns the user as it is after it.
func (s *Users) waitOn(ctx context.Context, q *db.Queries, out db.User, p Patch) (db.User, error) {
	now := s.now()
	if p.ExpiresAt != nil || p.ClearExpiry {
		if err := endWait(ctx, q, out.ID, now); err != nil {
			return out, err
		}
	}
	if p.StartsOnConnect == nil {
		return out, nil
	}
	waiting, err := Waiting(ctx, q, out.ID)
	switch {
	case err != nil:
		return out, err
	case *p.StartsOnConnect && !waiting:
		if err := mayWait(out, now); err != nil {
			return out, err
		}
		return out, waitForConnection(ctx, q, out.ID, now)
	case !*p.StartsOnConnect && waiting:
		if _, err := startWaiting(ctx, q, []int64{out.ID}, now, events.StartedByAdmin); err != nil {
			return out, err
		}
		// The clock moved on to now: the row as it is after.
		return q.GetUser(ctx, out.ID)
	}
	return out, nil
}

// LockFolder keeps a folder from being deleted until the transaction ends; a folder that
// is not there is the caller's mistake, not a missing record.
func LockFolder(ctx context.Context, q *db.Queries, id int64) error {
	if _, err := q.LockFolder(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return fieldErr("folder_id", "folder_not_found")
	} else if err != nil {
		return err
	}
	return nil
}

// Extend adds days to the current expiry, or to now if the term already ended.
// The three extensions read the user and write the new expiry in one transaction (Update); of an
// addon that acts in ctx they spend the budget (extendGranted).
func (s *Users) Extend(ctx context.Context, id int64, days int64) (db.User, error) {
	return s.extend(ctx, id, Extension{Days: days})
}

// MaxExtendDays bounds one extension by days: ten years. Every way to extend (Update's
// Patch, the bulk action, an addon's grant) is held to it here, not by its caller.
const MaxExtendDays = 3650

// ExtendOn is Extend on q's transaction, for a caller that writes more in it (an addon's
// grant with its key, its audit line and its event); the caller tells the nodes (Changed).
func (s *Users) ExtendOn(ctx context.Context, q *db.Queries, id, days int64) (db.User, error) {
	if days < 1 {
		return db.User{}, fieldErr("days", "bad_days")
	}
	return s.updateOn(ctx, q, id, Patch{Extend: &Extension{Days: days}})
}

// ExtendMonths adds n months: to the n-th billing day, or without one to the same day of
// the month (see AddMonths). A term that already ended restarts from now.
func (s *Users) ExtendMonths(ctx context.Context, id int64, n int) (db.User, error) {
	return s.extend(ctx, id, Extension{Months: n})
}
