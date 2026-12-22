package v3store

import (
	"context"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Build is a build of an installation as a slot of its grant approves it (§11.5).
type Build struct {
	// Rev is the slot's.
	Rev int64
	// Version is that of the manifest.
	Version        string
	Digest         string
	ManifestSHA256 string
	// Holder: the slot gives bot:holder, so the build gets the bot token.
	Holder bool
}

// Wanted is what the host is to make of an installation, by its state and its grant (§11.4, §11.5).
type Wanted struct {
	IID        string
	Ref        string
	Tier       addonauth.Tier
	SourceKind v3auth.SourceKind
	// SourceID is the source it came from, 0 for any other origin.
	SourceID int64
	// Removed: the admin removed it, and the host is to take away all it keeps of it. The rest is of
	// an installation that stays.
	Removed bool
	// Run: the host is to run Build. Otherwise the installation is to be stopped, and Build is the one
	// a start would run.
	Run   bool
	Build Build
	// Fallback is the build in force, for the host to go back to when Build, the approved update, does
	// not start. nil when Build is the build in force itself, and when that one is suspended: the
	// update is what lifts the suspension then.
	Fallback *Build
	// StopSeen is the id of the host's mark of a stop that the state and the grant already tell of, ""
	// for none (addon_runtime.host_stop_seen).
	StopSeen string
}

// Wanted is what the host is to make of every installation of protocol 3, by iid, in one query: of one
// moment. An installation with no grant is not among them, as no build of it is approved.
func (s *Installs) Wanted(ctx context.Context) ([]Wanted, error) {
	rows, err := s.q.ListAddonsWanted(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3store: what the host is to run: %w", err)
	}
	var all []Wanted
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].Iid == rows[0].Iid {
			n++
		}
		if w, ok := wantedOf(rows[:n]); ok {
			all = append(all, w)
		}
		rows = rows[n:]
	}
	return all, nil
}

// wantedOf is what the host is to make of the installation of rows, a row a slot of its grant; false
// for one that stays and has none. The slot to run is that of Resume and Start (grantSlots.toRun),
// while its approval holds: a suspended build does not run, nor does any of an installation that is
// stopped (v3auth.InstallState.Halted). An update approved over a suspension runs whatever the state
// says yet, as its handshake is what lifts the suspension.
func wantedOf(rows []db.ListAddonsWantedRow) (Wanted, bool) {
	first := rows[0]
	w := Wanted{IID: first.Iid, Ref: first.Ref, Tier: addonauth.Tier(first.Tier), SourceKind: v3auth.SourceKind(first.SourceKind),
		SourceID: first.SourceID, StopSeen: first.HostStopSeen}
	state := v3auth.InstallState(first.State)
	if state == v3auth.InstallRemoved {
		w.Removed = true
		return w, true
	}
	var slots grantSlots
	builds := map[v3auth.GrantSlot]Build{}
	for _, row := range rows {
		slot := v3auth.GrantSlot(row.Slot.String)
		grant := &v3auth.GrantRecord{Slot: slot, State: v3auth.GrantState(row.GrantState.String)}
		switch slot {
		case v3auth.SlotCurrent:
			slots.current = grant
		case v3auth.SlotNext:
			slots.next = grant
		}
		builds[slot] = Build{Rev: row.Rev.Int64, Version: row.Version.String, Digest: row.Digest.String,
			ManifestSHA256: row.ManifestSha256.String, Holder: row.Holder}
	}
	toRun := slots.toRun()
	if toRun == nil {
		return Wanted{}, false
	}
	w.Build = builds[toRun.Slot]
	w.Run = toRun.State == v3auth.GrantActive && !state.Halted()
	if w.Run && toRun.Slot == v3auth.SlotNext && slots.current != nil && slots.current.State == v3auth.GrantActive {
		inForce := builds[v3auth.SlotCurrent]
		w.Fallback = &inForce
	}
	return w, true
}

// Manifests are the bytes of the manifests of sha256s as they were signed, by the hex sha256; one the
// panel does not hold is left out.
func (s *Installs) Manifests(ctx context.Context, sha256s []string) (map[string][]byte, error) {
	rows, err := s.q.GetAddonManifestBodies(ctx, sha256s)
	if err != nil {
		return nil, fmt.Errorf("v3store: manifests %q: %w", sha256s, err)
	}
	bodies := make(map[string][]byte, len(rows))
	for _, row := range rows {
		bodies[row.Sha256] = row.Body
	}
	return bodies, nil
}
