package v3migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
)

// The codes of the warnings of the rights.
const (
	WarnGrantMissing    = "grant_missing"    // the panel knows of no rights the admin gave it in v2
	WarnGrantUnreadable = "grant_unreadable" // what it kept of them does not read
	WarnRightUnknown    = "right_unknown"    // Field is a right that is none of protocol 2
	WarnScopeWithheld   = "scope_withheld"   // Field is a scope the addon does not work without, which waits for the admin
)

// errNotScanned: the KV of the addon was not searched for the panel's credentials.
var errNotScanned = errors.New("v3migrate: the KV has not been searched yet")

// adopt brings an official addon over. Its KV is searched first: from the commit on, a version of v3 may
// read it.
func (m *Mover) adopt(ctx context.Context, w move) error {
	if err := m.d.Scanner.Scan(ctx, w.iid); err != nil {
		return err
	}
	newer := m.d.Newer(ctx, w.item.Index.Root, w.item.Ref)
	return m.d.Store.Tx(ctx, func(q *db.Queries) error {
		row, open, err := m.open(ctx, q, w.iid)
		if err != nil || !open {
			return err
		}
		if err := m.revokedSince(*w.item, newer); err != nil {
			return err
		}
		if !row.Scanned {
			return errNotScanned
		}
		return m.bringOver(ctx, q, w)
	})
}

// revokedSince refuses the version of item when newer, the catalog the panel has read after that of the plan,
// speaks against it: a plan is days old when what failed by it is tried again. What newer cannot tell, as a
// doc it lacks, holds nothing back: the plan has its own word on the version, and the scanner of trust judges
// what is installed.
func (m *Mover) revokedSince(item Item, newer *v3trust.Index) error {
	if newer == nil {
		return nil
	}
	decision, _ := v3trust.InstallVerdict(item.Version.Build(), m.d.Now(), newer)
	return decision.Refusal()
}

// open locks the row of iid in q, after the lock of the installations, and tells whether its move is still
// to be made. An addon that has an installation is settled by it.
func (m *Mover) open(ctx context.Context, q *db.Queries, iid string) (db.LockAddonMoveRow, bool, error) {
	if err := q.LockAddonInstalling(ctx); err != nil {
		return db.LockAddonMoveRow{}, false, err
	}
	row, err := q.LockAddonMove(ctx, iid)
	if err != nil || row.Outcome != outcomePending && row.Outcome != string(OutcomeFailed) {
		return row, false, err
	}
	inst, err := q.GetAddonInstallRow(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return row, true, nil
	}
	if err != nil {
		return row, false, err
	}
	return row, false, m.settle(ctx, q, iid, installedOutcome(inst), row.FromVersion, inst.Version, nil)
}

// bringOver writes the installation of w with its rights, its settings and its place in the feed.
func (m *Mover) bringOver(ctx context.Context, q *db.Queries, w move) error {
	item := w.item
	was, err := readV2(ctx, q, w)
	if err != nil {
		return err
	}
	carried := was.carry(*item)
	waits, err := m.d.Installer.Adopt(ctx, q, v3install.Adoption{
		Request: v3install.Request{Version: item.Version, Indexes: []*v3trust.Index{item.Index}, IID: w.iid, By: was.by},
		Kind:    was.kind, Details: was.told(*item, carried), HostFeatures: item.hostFeatures,
		Given: carried.Granted, Waits: len(carried.Missing) > 0, DataOf: was.version,
	})
	if err != nil {
		return err
	}
	warnings := was.warnings
	for _, right := range carried.Unknown {
		warnings = append(warnings, Warning{Code: WarnRightUnknown, Field: right})
	}
	outcome := OutcomeMoved
	if waits {
		outcome = OutcomePendingConsent
		for _, scope := range carried.Missing {
			warnings = append(warnings, Warning{Code: WarnScopeWithheld, Field: scope})
		}
	} else {
		moved, err := m.d.Settings.Move(ctx, q, w.iid)
		if err != nil {
			return err
		}
		warnings = append(warnings, moved.Warnings...)
		if err := m.moveCursor(ctx, q, w.iid, was); err != nil {
			return err
		}
	}
	return m.settle(ctx, q, w.iid, string(outcome), was.version, item.Version.Version, warnings)
}

// moveCursor puts the installation where the addon of v2 stood in the feed: its approval has put it at the
// end, past what came while the server was updated.
func (m *Mover) moveCursor(ctx context.Context, q *db.Queries, iid string, was v2Rights) error {
	if was.approvedAt == 0 {
		return nil
	}
	if err := q.MoveAddonV2Cursor(ctx, db.MoveAddonV2CursorParams{Iid: iid, Since: was.approvedAt, Now: m.d.Now().Unix()}); err != nil {
		return fmt.Errorf("v3migrate: the place of %q in the feed: %w", iid, err)
	}
	return nil
}

// v2Rights is what the panel knew of an official addon before the move.
type v2Rights struct {
	kind v3auth.ApprovalKind
	// version is what its data are of, "" where nobody knows, or for one the server did not have.
	version string
	perms   []string
	// approved is the version the admin approved perms for, by whom and when; zero without a grant.
	approved   string
	by         int64
	approvedAt int64
	warnings   []Warning
}

// readV2 reads what w was in v2. One the host runs as protocol 3 while the panel does not know it, as after a
// restore of the database alone, is official only when the panel had it from nowhere else.
func readV2(ctx context.Context, q *db.Queries, w move) (v2Rights, error) {
	if w.item.Fresh {
		return v2Rights{kind: v3auth.ApprovedAutoInstall}, nil
	}
	was := v2Rights{kind: v3auth.ApprovedMigrated}
	if w.item.From != nil {
		was.version = w.item.From.Version
	} else {
		origin, err := q.GetAddonV2Origin(ctx, w.iid)
		if err != nil {
			return was, fmt.Errorf("v3migrate: where %q came from: %w", w.iid, err)
		}
		if origin.SourceID != 0 || origin.Repo != "" {
			return was, errNotOfficial
		}
		was.version = origin.Version
	}
	if w.item.isAdapter() { // protocol 1 had no grants
		return was, nil
	}
	err := was.readGrant(ctx, q, w.iid)
	return was, err
}

func (was *v2Rights) readGrant(ctx context.Context, q *db.Queries, iid string) error {
	g, err := q.GetAddonGrant(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		was.warnings = append(was.warnings, Warning{Code: WarnGrantMissing})
		return nil
	}
	if err != nil {
		return fmt.Errorf("v3migrate: the grant %q had in v2: %w", iid, err)
	}
	was.approved, was.by, was.approvedAt = g.Version, g.ApprovedBy.Int64, g.ApprovedAt
	if was.perms, err = addons.DecodePermissions(g.Permissions); err != nil {
		was.perms = nil
		was.warnings = append(was.warnings, Warning{Code: WarnGrantUnreadable})
	}
	return nil
}

// carry is what the addon gets of the manifest of item: of its rights in v2, or for one the server did not
// have of the ceiling alone.
func (was v2Rights) carry(item Item) Carried {
	asked, tier := NeedsOf(item.Asks), spec.Tier(item.Version.Tier)
	if item.isAdapter() { // it asks no scope (coversAdapter)
		return Carry(asked, was.perms, nil, tier)
	}
	var c Carried
	if item.Fresh {
		c = ceiled(asked, spec.OfficialBotCeiling, tier)
	} else {
		c = Carry(asked, was.perms, spec.OfficialBotCeiling, tier)
	}
	for _, e := range besides(item.Asks.Grant, spec.OfficialBotPoints, tier) {
		c.Withheld, c.Missing = append(c.Withheld, e), append(c.Missing, e.Item)
	}
	return c
}

// told is what the journal says of the move.
func (was v2Rights) told(item Item, c Carried) map[string]any {
	scopes := make([]string, 0, len(c.Granted))
	for _, p := range c.Granted {
		scopes = append(scopes, p.Scope)
	}
	slices.Sort(scopes)
	told := map[string]any{"ref": item.Ref, "version": item.Version.Version, "scopes": scopes, "narrowed": changes(c.Narrowed), "withheld": changes(c.Withheld)}
	if was.version != "" {
		told["from"] = was.version
	}
	if was.approvedAt != 0 {
		told["approved_version"], told["approved_at"] = was.approved, was.approvedAt
	}
	return told
}

func changes(entries []spec.DiffEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.String())
	}
	return out
}
