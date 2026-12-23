package v3store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// InstallCard is an installation as its admin sees it (§4.9, §11.4).
type InstallCard struct {
	// Install has the slot current of its grant as Grant, whichever build the host runs, and an
	// approved update's as Next. What only the host knows of it is not there.
	Install     v3auth.Install
	PublisherFP string
	// FormerFPs are the keys this very installation belonged to before (v3trust.Installed.Former).
	FormerFPs []string
	// Source is the title of the source an admin added that it came from, "" for any other.
	Source               string
	CreatedAt, UpdatedAt time.Time
	// Current and Next are the builds of the two slots, nil where the slot is.
	Current, Next *CardBuild
}

// CardBuild is the build a slot of a grant was approved for.
type CardBuild struct {
	Version string
	// Manifest is what the slot was approved with, as its author signed it.
	Manifest   []byte
	ApprovedAt time.Time
}

// Cards are the installations of protocol 3 by iid, without the removed ones, in one query: the admin
// put each there by hand, so there are few of them.
func (s *Grants) Cards(ctx context.Context, q *db.Queries) ([]InstallCard, error) {
	return readCards(ctx, q, sql.NullString{})
}

// Card is one of Cards; v3auth.ErrNotFound for none, a removed one included. In the transaction of a
// change it is what the change starts from.
func (s *Grants) Card(ctx context.Context, q *db.Queries, iid string) (InstallCard, error) {
	cards, err := readCards(ctx, q, sql.NullString{String: iid, Valid: true})
	if err != nil {
		return InstallCard{}, err
	}
	if len(cards) == 0 {
		return InstallCard{}, v3auth.ErrNotFound
	}
	return cards[0], nil
}

func readCards(ctx context.Context, q *db.Queries, iid sql.NullString) ([]InstallCard, error) {
	rows, err := q.ListAddonInstallCards(ctx, iid)
	if err != nil {
		return nil, fmt.Errorf("v3store: the installations for their admin: %w", err)
	}
	var cards []InstallCard
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].Iid == rows[0].Iid {
			n++
		}
		card, err := cardOf(rows[:n])
		if err != nil {
			return nil, fmt.Errorf("v3store: install %q: %w", rows[0].Iid, err)
		}
		cards, rows = append(cards, card), rows[n:]
	}
	return cards, nil
}

// cardOf is the card of the installation of rows, a row a slot of its grant.
func cardOf(rows []db.ListAddonInstallCardsRow) (InstallCard, error) {
	first := rows[0]
	card := InstallCard{PublisherFP: first.PublisherFp, FormerFPs: first.FormerFps, Source: first.SourceTitle, CreatedAt: time.Unix(first.CreatedAt, 0), UpdatedAt: time.Unix(first.UpdatedAt, 0)}
	slots := make([]db.GetAddonInstallV3Row, len(rows))
	for i, row := range rows {
		slots[i] = slotRow(row)
		build := &CardBuild{Version: row.GrantVersion.String, Manifest: row.GrantManifest, ApprovedAt: timeOf(row.ApprovedAt)}
		switch v3auth.GrantSlot(row.Slot.String) {
		case v3auth.SlotCurrent:
			card.Current = build
		case v3auth.SlotNext:
			card.Next = build
		}
	}
	inst, held, err := installOf(slots)
	if err != nil {
		return InstallCard{}, err
	}
	inst.Grant, inst.Next = held.current, held.next
	card.Install = inst
	return card, nil
}

// slotRow is the part of row that says what the installation may do.
func slotRow(row db.ListAddonInstallCardsRow) db.GetAddonInstallV3Row {
	return db.GetAddonInstallV3Row{
		Iid: row.Iid, Ref: row.Ref, Version: row.Version, Tier: row.Tier, State: row.State, StateReason: row.StateReason,
		SourceKind: row.SourceKind, SourceID: row.SourceID, ManifestSha256: row.ManifestSha256, PublicChats: row.PublicChats,
		Slot: row.Slot, GrantRev: row.GrantRev, AskedRev: row.AskedRev, GrantState: row.GrantState, SuspendReason: row.SuspendReason, SuspendedAt: row.SuspendedAt,
		GrantDigest: row.GrantDigest, GrantManifestSha256: row.GrantManifestSha256, ConsentSha256: row.ConsentSha256,
		Permissions: row.Permissions, Segments: row.Segments, ContactsWindowDays: row.ContactsWindowDays,
		DeniedOptional: row.DeniedOptional, Inactive: row.Inactive, Events: row.Events, UiBundle: row.UiBundle, PaymentProvider: row.PaymentProvider,
		ApprovedBy: row.ApprovedBy, ApprovedEpoch: row.ApprovedEpoch, DevUntil: row.DevUntil,
	}
}
