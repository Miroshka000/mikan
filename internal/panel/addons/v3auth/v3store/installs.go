// Package v3store keeps the stores of v3auth in PostgreSQL: the installations and their
// grants, the session tokens, the interactions, the objects open to an installation, the
// idempotency keys and the budgets, in the tables of migration 0105_addons_v3.sql. Each call
// is one query or one short transaction without network I/O; the stores that work in the
// caller's transaction take its *db.Queries.
package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// HostRuntime is the host's state of a running installation (§5.1): its container's epoch,
// the digest it runs and its address on the bridge, 127.0.0.1 for an external process.
type HostRuntime struct {
	Epoch         int64
	RunningDigest string
	Addr          netip.Addr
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
// Limits are the numbers of the windowed budgets and caps; Lists, apart from them, the
// allowlist budgets such as the tariffs of users:create, as spec.Permission keeps them.
type StoredPermission struct {
	Objects []addonauth.Selector   `json:"objects"`
	Fields  []addonauth.FieldClass `json:"fields"`
	Limits  map[string]int64       `json:"limits,omitempty"`
	Lists   map[string][]int64     `json:"lists,omitempty"`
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

// InstallByIID is the installation of protocol 3 with its grant. One the host does not run
// has no address and epoch 0: the token service then refuses it by the peer's address.
func (s *Installs) InstallByIID(ctx context.Context, iid string) (v3auth.Install, error) {
	row, err := s.q.GetAddonInstallV3(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	inst, err := installOf(row)
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if rt, ok := s.host.Runtime(iid); ok {
		inst.Epoch, inst.RunningDigest, inst.Addr = rt.Epoch, rt.RunningDigest, rt.Addr
	}
	return inst, nil
}

func (s *Installs) InstallByBootstrap(ctx context.Context, sha256Hex string) (v3auth.Install, error) {
	return s.byCredential(ctx, s.host.Bootstrap, sha256Hex)
}

func (s *Installs) InstallByBotToken(ctx context.Context, sha256Hex string) (v3auth.Install, error) {
	return s.byCredential(ctx, s.host.BotToken, sha256Hex)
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

func installOf(row db.GetAddonInstallV3Row) (v3auth.Install, error) {
	inst := v3auth.Install{IID: row.Iid, Ref: row.Ref, Version: row.Version, Tier: addonauth.Tier(row.Tier)}
	if !row.GrantRev.Valid {
		return inst, nil
	}
	grant, err := grantOf(row)
	if err != nil {
		return v3auth.Install{}, err
	}
	inst.Grant = &grant
	return inst, nil
}

func grantOf(row db.GetAddonInstallV3Row) (v3auth.GrantRecord, error) {
	var stored map[string]StoredPermission
	if err := json.Unmarshal([]byte(row.Permissions), &stored); err != nil {
		return v3auth.GrantRecord{}, fmt.Errorf("grant permissions: %w", err)
	}
	var segments map[string]v3auth.Segment
	if err := json.Unmarshal([]byte(row.Segments), &segments); err != nil {
		return v3auth.GrantRecord{}, fmt.Errorf("grant segments: %w", err)
	}
	permissions := make(addonauth.Grant, len(stored))
	allowlists := map[string]map[string][]int64{}
	for scope, p := range stored {
		permissions[scope] = addonauth.Permission{Objects: p.Objects, Fields: p.Fields, Limits: p.Limits}
		if len(p.Lists) > 0 {
			allowlists[scope] = p.Lists
		}
	}
	return v3auth.GrantRecord{
		Rev:                row.GrantRev.Int64,
		State:              v3auth.GrantState(row.GrantState.String),
		Digest:             row.GrantDigest.String,
		Permissions:        permissions,
		Allowlists:         allowlists,
		Segments:           segments,
		ContactsWindowDays: int(row.ContactsWindowDays.Int32),
		ApprovedBy:         row.ApprovedBy.Int64,
		DevMode:            row.DevMode.Bool,
	}, nil
}
