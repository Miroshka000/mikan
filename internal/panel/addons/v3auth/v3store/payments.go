package v3store

import (
	"context"
	"database/sql"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Payments reads the payment adapters among the installations (§8.14).
type Payments struct {
	q    *db.Queries
	host HostState
}

// NewPayments reads the installations through q and what the host runs from host.
func NewPayments(q *db.Queries, host HostState) *Payments {
	return &Payments{q: q, host: host}
}

// PaymentAdapter is an installation whose build in force takes payments.
type PaymentAdapter struct {
	IID   string
	State v3auth.InstallState
	// StoppedByHost: the host holds it stopped by a mark of its own, whatever State says yet.
	StoppedByHost bool
	// Grant is the slot of the build the host runs. It has what says which build that is and whether
	// it may work, and nothing of what it may do.
	Grant v3auth.GrantRecord
	// Enabled: the admin offers the method. Values is the JSON of what he saved in the form.
	Enabled bool
	Values  string
}

// PaymentAdapters is what one read of them gives.
type PaymentAdapters struct {
	Adapters []PaymentAdapter // by iid
	// Manifests are those of the builds, an approved update's too, by their hex sha256: empty for one
	// the caller has.
	Manifests map[string][]byte
}

// Adapters are the payment adapters, or the one of iid when it is not "", in one query: nothing for an
// iid that is none. known are the manifests the caller has. An update's build stands for its adapter
// once the host runs it, before the handshake that makes it current.
func (s *Payments) Adapters(ctx context.Context, iid string, known []string) (PaymentAdapters, error) {
	rows, err := s.q.ListAddonPaymentAdapters(ctx, db.ListAddonPaymentAdaptersParams{
		Known: orEmpty(known), Iid: sql.NullString{String: iid, Valid: iid != ""}})
	if err != nil {
		return PaymentAdapters{}, fmt.Errorf("v3store: the payment adapters: %w", err)
	}
	read := PaymentAdapters{Manifests: make(map[string][]byte, len(rows))}
	for _, row := range rows {
		read.Manifests[row.ManifestSha256] = row.Body
	}
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].Iid == rows[0].Iid {
			n++
		}
		if a, ok := s.adapterOf(rows[:n]); ok {
			read.Adapters = append(read.Adapters, a)
		}
		rows = rows[n:]
	}
	return read, nil
}

// adapterOf is the adapter of rows, a row a slot of its grant; false when the build the host runs takes
// no payments.
func (s *Payments) adapterOf(rows []db.ListAddonPaymentAdaptersRow) (PaymentAdapter, bool) {
	first := rows[0]
	var inst v3auth.Install
	if rt, ok := s.host.Runtime(first.Iid); ok {
		inst.Epoch, inst.StoppedByHost = rt.Epoch, rt.Stopped
		inst.RunningDigest, inst.RunningManifestSHA256 = rt.RunningDigest, rt.ManifestSHA256
	}
	for _, row := range rows {
		grant := &v3auth.GrantRecord{Slot: v3auth.GrantSlot(row.Slot), State: v3auth.GrantState(row.GrantState), Digest: row.Digest,
			ManifestSHA256: row.ManifestSha256, ApprovedEpoch: row.ApprovedEpoch, PaymentProvider: row.PaymentProvider, DevUntil: timeOf(row.DevUntil)}
		if grant.Slot == v3auth.SlotNext {
			inst.Next = grant
		} else {
			inst.Grant = grant
		}
	}
	grant := inst.HandshakeGrant()
	if grant == nil || !grant.PaymentProvider {
		return PaymentAdapter{}, false
	}
	return PaymentAdapter{IID: first.Iid, State: v3auth.InstallState(first.State), StoppedByHost: inst.StoppedByHost,
		Grant: *grant, Enabled: first.Enabled, Values: first.SavedValues}, true
}

// Known: a provider that sends a webhook to iid is to send it again later, as the adapter is there or
// is to come (§8.14). It is false for one that was removed or never was.
func (s *Payments) Known(ctx context.Context, iid string) (bool, error) {
	known, err := s.q.IsAddonPaymentKnown(ctx, iid)
	if err != nil {
		return false, fmt.Errorf("v3store: whether %q is a payment method: %w", iid, err)
	}
	return known, nil
}
