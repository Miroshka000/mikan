package domain

import (
	"context"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/store/db"
)

// The admin list's bulk actions: one action on many users, on one transaction.

// Bulk actions of the admin's list.
const (
	BulkExtend  = "extend"
	BulkReset   = "reset"
	BulkDisable = "disable"
	BulkEnable  = "enable"
	BulkDelete  = "delete"
	// Visibility in the panel does not change node policies.
	BulkHide   = "hide"
	BulkUnhide = "unhide"
	BulkMove   = "move" // moving folders can change traffic filters
	// BulkGroup puts the users into a group of their own: what they may connect to follows it.
	BulkGroup = "group"
)

// BulkOpt is what an action needs besides the users.
type BulkOpt struct {
	// Days is for BulkExtend (0: one paid period).
	Days int64
	// Folder is where BulkMove puts the users; nil takes them out of their folders.
	Folder *int64
	// Group is the group BulkGroup gives the users; nil takes them out of their own groups,
	// back to their tariffs'.
	Group *int64
}

// extension is what BulkExtend adds to each user's term.
func (o BulkOpt) extension() Extension { return Extension{Days: o.Days, Period: o.Days <= 0} }

// checkBulk refuses an action Bulk does not know, and one it knows with a bad option.
func checkBulk(action string, opt BulkOpt) error {
	switch action {
	case BulkExtend, BulkReset, BulkDisable, BulkEnable, BulkDelete, BulkHide, BulkUnhide, BulkMove, BulkGroup:
	default:
		return fmt.Errorf("bulk action %q", action)
	}
	if action == BulkExtend && opt.Days > MaxExtendDays {
		return fieldErr("days", "bad_days")
	}
	return nil
}

// bulkIDs are the users a bulk action is asked for, each once, in id order: the order the
// rows are locked in.
func bulkIDs(ids []int64) []int64 {
	want := slices.Clone(ids)
	slices.Sort(want)
	return slices.Compact(want)
}

// Bulk does one action, act, to every user of ids in one transaction: all of them, or, if one
// fails, none (half a list applied, and no record of it, was what a loop of single
// changes left behind). A user that is gone is skipped; a user listed twice is done once.
// It returns how many users changed.
//
// The users are locked in ID order and changed by a few set-based statements.
func (s *Users) Bulk(ctx context.Context, ids []int64, act string, opt BulkOpt) (int, error) {
	if err := checkBulk(act, opt); err != nil {
		return 0, err
	}
	want := bulkIDs(ids)
	done := 0
	err := s.st.TxRC(ctx, func(q *db.Queries) error {
		done = 0
		if err := lockBulkTargets(ctx, q, act, opt); err != nil {
			return err
		}
		lock := q.LockUserRows
		if act == BulkDelete {
			lock = q.LockUserRowsForDelete
		}
		users, err := lock(ctx, want)
		if err != nil || len(users) == 0 {
			return err
		}
		found := make([]int64, len(users))
		for i, u := range users {
			found[i] = u.ID
		}
		now := s.now()
		before, err := LookAtUsers(ctx, q, now, toldOfBulk(act, found))
		if err != nil {
			return err
		}
		if err := applyBulk(ctx, q, act, opt, users, found, now); err != nil {
			return err
		}
		done = len(found)
		return before.Tell(ctx, q, action.By(ctx))
	})
	if err != nil {
		return 0, err
	}
	if done > 0 && act != BulkHide && act != BulkUnhide {
		s.Changed()
	}
	return done, nil
}

// toldOfBulk are the users, of those found, whose change by act the addons are told of
// (events.UserUpdated): nobody of a new traffic period, as the counters move all the time, of the
// admin's own deletion and of who is shown in the list.
func toldOfBulk(act string, found []int64) []int64 {
	switch act {
	case BulkExtend, BulkDisable, BulkEnable, BulkMove, BulkGroup:
		return found
	}
	return nil
}

// lockBulkTargets locks the folder or the group the users go into before the users: the
// order a deleted folder takes its own. The group too.
func lockBulkTargets(ctx context.Context, q *db.Queries, action string, opt BulkOpt) error {
	if action == BulkMove && opt.Folder != nil {
		if err := LockFolder(ctx, q, *opt.Folder); err != nil {
			return err
		}
	}
	if action == BulkGroup && opt.Group != nil {
		return LockGroups(ctx, q, "group_id", *opt.Group)
	}
	return nil
}

// applyBulk does action to users, locked on q's transaction; found are their ids.
func applyBulk(ctx context.Context, q *db.Queries, action string, opt BulkOpt, users []db.User, found []int64, now time.Time) error {
	switch action {
	case BulkExtend:
		ext := opt.extension()
		p := db.SetUsersExpiryParams{UpdatedAt: now.Unix(), Ids: found, ExpiresAt: make([]int64, len(users))}
		for i, u := range users {
			p.ExpiresAt[i] = ext.until(now, u.ExpiresAt, u.BillingDay).Unix()
		}
		return q.SetUsersExpiry(ctx, p)
	case BulkReset:
		return startPeriods(ctx, q, found, now)
	case BulkDisable, BulkEnable:
		status := "active"
		if action == BulkDisable {
			status = "disabled"
		}
		return q.SetUsersStatus(ctx, db.SetUsersStatusParams{Status: status, UpdatedAt: now.Unix(), Ids: found})
	case BulkDelete:
		return deleteUsers(ctx, q, found, now.Unix())
	case BulkHide, BulkUnhide:
		return q.SetUsersHidden(ctx, db.SetUsersHiddenParams{Hidden: Flag(action == BulkHide), UpdatedAt: now.Unix(), Ids: found})
	case BulkMove:
		folder := NullInt(opt.Folder)
		return q.SetUsersFolder(ctx, db.SetUsersFolderParams{FolderID: folder, UpdatedAt: now.Unix(), Ids: found})
	case BulkGroup:
		if opt.Group != nil {
			return q.SetUsersGroup(ctx, db.SetUsersGroupParams{Ids: found, GroupID: *opt.Group})
		}
		return q.ClearUsersGroup(ctx, found)
	}
	return nil
}
