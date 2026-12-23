// Package v3store keeps the stores of v3auth in PostgreSQL: the installations, their grants
// and manifests, the session tokens, the interactions, the objects open to an installation,
// the idempotency keys and the budgets, in the tables of migration 0105_addons_v3.sql. Each
// call is one query or one short transaction without network I/O; the stores that work in the
// caller's transaction take its *db.Queries.
package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// HostRuntime is the host's state of an installation (§5.1): its container's epoch, the build of
// that epoch and its address on the bridge, 127.0.0.1 for an external process.
type HostRuntime struct {
	Epoch         int64
	RunningDigest string
	// ManifestSHA256 is the hex sha256 of the manifest the host runs the digest by: an update of
	// the manifest alone keeps the digest. "" when the host names none.
	ManifestSHA256 string
	Addr           netip.Addr
	// Stopped: the host holds the installation stopped by a mark of its own (§4.9). It keeps its
	// address, and no credential of it opens anything (v3auth.Install.StoppedByHost).
	Stopped bool
}

// HostCredential is the installation and epoch a bootstrap or bot token was issued for.
type HostCredential struct {
	IID   string
	Epoch int64
}

// HostState is the host's state as the panel holds it in memory: the credentials live there
// by their sha256 and never in the database.
type HostState interface {
	Runtime(iid string) (HostRuntime, bool)
	Bootstrap(sha256Hex string) (HostCredential, bool)
	BotToken(sha256Hex string) (HostCredential, bool)
}

// StoredPermission is one scope of addon_grants_v3.permissions as the consent writes it.
// Limits are the numbers of the windowed budgets and caps; Lists and Ranges, apart from them,
// the allowlist budgets such as the tariffs of users:create and the range ones such as the
// price bounds of catalog:write by currency, as spec.Permission keeps them.
type StoredPermission struct {
	Objects []addonauth.Selector          `json:"objects"`
	Fields  []addonauth.FieldClass        `json:"fields"`
	Limits  map[string]int64              `json:"limits,omitempty"`
	Lists   map[string][]int64            `json:"lists,omitempty"`
	Ranges  map[string]v3auth.PriceRanges `json:"ranges,omitempty"`
}

// Installs is v3auth.InstallStore: a row of addon_installs with its grant, joined with the
// host's state.
type Installs struct {
	q    *db.Queries
	host HostState
}

var _ v3auth.InstallStore = (*Installs)(nil)

// NewInstalls reads the installations through q and the running containers from host.
func NewInstalls(q *db.Queries, host HostState) *Installs {
	return &Installs{q: q, host: host}
}

// InstallByIID is the installation of protocol 3 with the grant of the build the host runs
// (§11.5). One the host does not run has no address and epoch 0: the token service then
// refuses it by the peer's address.
func (s *Installs) InstallByIID(ctx context.Context, iid string) (v3auth.Install, error) {
	rows, err := s.q.GetAddonInstallV3(ctx, iid)
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if len(rows) == 0 {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	inst, slots, err := installOf(rows)
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if rt, ok := s.host.Runtime(iid); ok {
		inst.Epoch, inst.Addr, inst.StoppedByHost = rt.Epoch, rt.Addr, rt.Stopped
		inst.RunningDigest, inst.RunningManifestSHA256 = rt.RunningDigest, rt.ManifestSHA256
	}
	inst.Grant, inst.Next = slots.running(inst.RunningDigest), slots.next
	return inst, nil
}

// BootstrapOwner implements v3auth.InstallStore from the host's state alone.
func (s *Installs) BootstrapOwner(sha256Hex string) (string, netip.Addr, bool) {
	cred, ok := s.host.Bootstrap(sha256Hex)
	if !ok {
		return "", netip.Addr{}, false
	}
	rt, ok := s.host.Runtime(cred.IID)
	return cred.IID, rt.Addr, ok
}

func (s *Installs) InstallByBootstrap(ctx context.Context, sha256Hex string) (v3auth.Install, error) {
	return s.byCredential(ctx, s.host.Bootstrap, sha256Hex)
}

// InstallByBotToken implements v3auth.InstallStore. The token acts by the build of its epoch before
// any handshake makes that build the installation's, so its version is read of the manifest then.
func (s *Installs) InstallByBotToken(ctx context.Context, sha256Hex string) (v3auth.Install, error) {
	inst, err := s.byCredential(ctx, s.host.BotToken, sha256Hex)
	if err != nil {
		return v3auth.Install{}, err
	}
	if g := inst.HandshakeGrant(); g != nil && g.ManifestSHA256 != inst.ManifestSHA256 {
		if inst.Version, err = s.q.GetAddonManifestVersion(ctx, g.ManifestSHA256); err != nil {
			return v3auth.Install{}, fmt.Errorf("v3store: the version of the build %q acts by: %w", inst.IID, err)
		}
	}
	return inst, nil
}

func (s *Installs) byCredential(ctx context.Context, find func(string) (HostCredential, bool), hash string) (v3auth.Install, error) {
	cred, ok := find(hash)
	if !ok {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	inst, err := s.InstallByIID(ctx, cred.IID)
	if err != nil {
		return v3auth.Install{}, err
	}
	inst.CredentialEpoch = cred.Epoch
	return inst, nil
}

// grantSlots are the slots of an installation's grant, nil where it has none.
type grantSlots struct{ current, next *v3auth.GrantRecord }

// running is the slot approved for the build of digest, current first: next takes over at the
// handshake that makes it current, for the very build that runs as well. With neither, the
// grant there is, whose digest the token service refuses (grant_digest).
func (s grantSlots) running(digest string) *v3auth.GrantRecord {
	switch {
	case s.current != nil && s.current.Digest == digest:
		return s.current
	case s.next != nil && s.next.Digest == digest:
		return s.next
	case s.current != nil:
		return s.current
	}
	return s.next
}

// installOf is the installation of rows, a row a slot of its grant, and its slots.
func installOf(rows []db.GetAddonInstallV3Row) (v3auth.Install, grantSlots, error) {
	first := rows[0]
	inst := v3auth.Install{
		IID: first.Iid, Ref: first.Ref, Version: first.Version, Tier: addonauth.Tier(first.Tier),
		State: v3auth.InstallState(first.State), StateReason: first.StateReason,
		SourceKind: v3auth.SourceKind(first.SourceKind), SourceID: first.SourceID.Int64, ManifestSHA256: first.ManifestSha256.String,
		PublicChats: first.PublicChats,
	}
	var slots grantSlots
	for _, row := range rows {
		if !row.Slot.Valid {
			continue // the one row of an installation without a grant
		}
		grant, err := grantOf(row)
		if err != nil {
			return v3auth.Install{}, grantSlots{}, fmt.Errorf("grant %s: %w", row.Slot.String, err)
		}
		switch grant.Slot {
		case v3auth.SlotCurrent:
			slots.current = &grant
		case v3auth.SlotNext:
			slots.next = &grant
		default:
			return v3auth.Install{}, grantSlots{}, fmt.Errorf("grant of an unknown slot %q", grant.Slot)
		}
	}
	return inst, slots, nil
}

func grantOf(row db.GetAddonInstallV3Row) (v3auth.GrantRecord, error) {
	g := v3auth.GrantRecord{
		Slot:               v3auth.GrantSlot(row.Slot.String),
		Rev:                row.GrantRev.Int64,
		AskedRev:           row.AskedRev,
		State:              v3auth.GrantState(row.GrantState.String),
		Reason:             v3auth.SuspendReason(row.SuspendReason.String),
		SuspendedAt:        timeOf(row.SuspendedAt),
		Digest:             row.GrantDigest.String,
		ManifestSHA256:     row.GrantManifestSha256.String,
		ConsentSHA256:      row.ConsentSha256.String,
		ContactsWindowDays: int(row.ContactsWindowDays.Int32),
		DeniedOptional:     row.DeniedOptional,
		Events:             row.Events,
		UIBundle:           row.UiBundle.String,
		PaymentProvider:    row.PaymentProvider.Bool,
		ApprovedBy:         row.ApprovedBy.Int64,
		ApprovedEpoch:      row.ApprovedEpoch.Int64,
		DevUntil:           timeOf(row.DevUntil),
	}
	if err := setPermissions(&g, row.Permissions); err != nil {
		return v3auth.GrantRecord{}, err
	}
	if err := json.Unmarshal([]byte(row.Segments), &g.Segments); err != nil {
		return v3auth.GrantRecord{}, fmt.Errorf("segments: %w", err)
	}
	if err := json.Unmarshal([]byte(row.Inactive), &g.Inactive); err != nil {
		return v3auth.GrantRecord{}, fmt.Errorf("inactive: %w", err)
	}
	return g, nil
}

// setPermissions puts the permissions of doc into g: what addonauth decides by and, apart
// from it, the allowlist and range budgets of each scope.
func setPermissions(g *v3auth.GrantRecord, doc string) error {
	var stored map[string]StoredPermission
	if err := json.Unmarshal([]byte(doc), &stored); err != nil {
		return fmt.Errorf("permissions: %w", err)
	}
	g.Permissions = make(addonauth.Grant, len(stored))
	g.Allowlists = map[string]map[string][]int64{}
	g.Ranges = map[string]map[string]v3auth.PriceRanges{}
	for scope, p := range stored {
		g.Permissions[scope] = addonauth.Permission{Objects: p.Objects, Fields: p.Fields, Limits: p.Limits}
		if len(p.Lists) > 0 {
			g.Allowlists[scope] = p.Lists
		}
		if len(p.Ranges) > 0 {
			g.Ranges[scope] = p.Ranges
		}
	}
	return nil
}

// EgressLimit is the MiB a day the admin left iid of egress_mib_per_day, NULL while it has all its tier
// gives; v3auth.ErrNotFound for an installation that is not there or is removed.
func EgressLimit(ctx context.Context, q *db.Queries, iid string) (sql.NullInt32, error) {
	left, err := q.GetAddonEgressLimit(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.NullInt32{}, v3auth.ErrNotFound
	}
	if err != nil {
		return sql.NullInt32{}, fmt.Errorf("v3store: the egress limit of %q: %w", iid, err)
	}
	return left, nil
}

// SetEgressLimit changes the EgressLimit of iid from was to left, with a line of the journal; it is one
// transaction's. v3auth.ErrStale: it is was no more, or the installation is removed.
func SetEgressLimit(ctx context.Context, q *db.Queries, iid string, was, left sql.NullInt32, by int64, now time.Time) error {
	n, err := q.SetAddonEgressLimit(ctx, db.SetAddonEgressLimitParams{Iid: iid, Was: was, MibPerDay: left})
	if err != nil {
		return fmt.Errorf("v3store: set the egress limit of %q: %w", iid, err)
	}
	if n == 0 {
		return v3auth.ErrStale
	}
	return writeAudit(ctx, q, now, by, "addon.egress_limit", iid, map[string]any{"mib_per_day": int32OrNil(left), "was": int32OrNil(was)})
}

func int32OrNil(v sql.NullInt32) *int32 {
	if !v.Valid {
		return nil
	}
	return &v.Int32
}

// timeOf is a column of unix seconds; zero for NULL.
func timeOf(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.Unix(v.Int64, 0)
}
