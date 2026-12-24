package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/store/db"
)

type Entry struct {
	AdminID    int64 // 0 = system or CLI
	Action     string
	TargetType string
	TargetID   string
	IP         string
	Details    any // must not contain secrets
}

// Actor is how a line names who acted when it was not an admin: Details["actor"]. An admin
// is AdminID; the system and the console leave both empty.
const (
	ActorSubscriber = "subscriber"
	actorAddon      = "addon:"
	actorSupport    = "support:"
)

// AddonActor is the actor of a line written for an addon acting on a permission the admin
// approved: "addon:<id>". It is what tells such a line from the admin's own.
func AddonActor(id string) string { return actorAddon + id }

// ActorSupport is the actor of a line written for a support operator acting on a grant the
// admin opened: "support:<grant id>". The journal's lines about the grant itself are
// support.grant, support.enter, support.revoke and support.expire (target_type
// support_grant, target_id the grant id).
func ActorSupport(grantID int64) string { return actorSupport + strconv.FormatInt(grantID, 10) }

// TargetSupportGrant is the target_type of the support.* lines.
const TargetSupportGrant = "support_grant"

// Write adds the line e. A line written in the call of an addon, by the domain too, keeps its
// installation (action.AddonIID).
func Write(ctx context.Context, q *db.Queries, now time.Time, e Entry) error {
	_, err := insert(ctx, q, now, e)
	return err
}

// WriteTargets adds a line for each of targets, which e did one thing to: by the target's id, its
// details. The target and the details of e itself are not read.
func WriteTargets(ctx context.Context, q *db.Queries, now time.Time, e Entry, targets map[string]any) error {
	if len(targets) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(targets))
	details := make([]string, len(ids))
	for i, id := range ids {
		raw, err := json.Marshal(targets[id])
		if err != nil {
			return err
		}
		details[i] = string(raw)
	}
	return q.InsertAuditOfTargets(ctx, db.InsertAuditOfTargetsParams{
		Ts:         now.Unix(),
		AdminID:    sql.NullInt64{Int64: e.AdminID, Valid: e.AdminID != 0},
		Action:     e.Action,
		TargetType: nullString(e.TargetType),
		Ip:         nullString(e.IP),
		AddonIid:   nullString(action.AddonIID(ctx)),
		TargetIds:  ids,
		Details:    details,
	})
}

func insert(ctx context.Context, q *db.Queries, now time.Time, e Entry) (int64, error) {
	details, err := detailsOf(e)
	if err != nil {
		return 0, err
	}
	return q.InsertAudit(ctx, db.InsertAuditParams{
		Ts:         now.Unix(),
		AdminID:    sql.NullInt64{Int64: e.AdminID, Valid: e.AdminID != 0},
		Action:     e.Action,
		TargetType: nullString(e.TargetType),
		TargetID:   nullString(e.TargetID),
		Ip:         nullString(e.IP),
		Details:    details,
		AddonIid:   nullString(action.AddonIID(ctx)),
	})
}

// Journal writes the line of an addon's action in two steps (spec §6.9): Open in the action's
// transaction with what is known of the call, Fill once its handler has said what it did.
type Journal struct{}

// Open adds the line e and gives its id.
func (Journal) Open(ctx context.Context, q *db.Queries, now time.Time, e Entry) (int64, error) {
	return insert(ctx, q, now, e)
}

// Fill makes the line id say e. When and who stay: the time, the admin, the installation and the
// address it was opened with.
func (Journal) Fill(ctx context.Context, q *db.Queries, id int64, e Entry) error {
	details, err := detailsOf(e)
	if err != nil {
		return err
	}
	return q.FillAuditLine(ctx, db.FillAuditLineParams{ID: id, Action: e.Action, TargetType: nullString(e.TargetType), TargetID: nullString(e.TargetID), Details: details})
}

func detailsOf(e Entry) (sql.NullString, error) {
	if e.Details == nil {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(e.Details)
	return sql.NullString{String: string(raw), Valid: err == nil}, err
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
