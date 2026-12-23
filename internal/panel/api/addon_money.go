package api

import (
	"context"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// The payments, top-ups, promo codes and campaigns as an addon reads them: what its grant opens and
// no sum over the rest (operations/bot.yaml, catalog.yaml).

// paymentsPage is a page of the payments; next is the cursor of the one after it, an addon's alone.
type paymentsPage struct {
	rows []db.ListPaymentsRow
	next *string
}

// topupsPage is a page of the top-ups, as paymentsPage.
type topupsPage struct {
	rows []db.ListTopupsRow
	next *string
}

// openMoney is what f opens as the lists of money take it. An own payment or top-up is one the
// installation made, and a contact's is one the contact paid, so neither goes by open_users: that
// would open what others paid for a subscription the installation made or a contact now has.
func (h *handlers) openMoney(f v3auth.ListFilter) (users v3store.OpenUsers, madeBy, payersOf string) {
	users = v3store.OpenUsersOf(f, h.d.Now())
	madeBy, payersOf = users.OwnIID, users.ContactsIID
	users.OwnIID, users.ContactsIID = "", ""
	return users, madeBy, payersOf
}

func (h *handlers) openPayments(ctx context.Context, in *listPaymentsInput, opens v3auth.ListFilter) (paymentsPage, error) {
	page, err := addonPage(ctx, "list-payments", pageQuery{cursor: in.Cursor, limit: int(in.Limit)})
	if err != nil {
		return paymentsPage{}, err
	}
	page = page.below(in.Before)
	o, madeBy, payersOf := h.openMoney(opens)
	found, err := h.d.Store.Q.ListOpenPayments(ctx, db.ListOpenPaymentsParams{
		AllUsers: o.All, OwnIid: o.OwnIID, ContactsIid: o.ContactsIID, ContactsSince: o.ContactsSince, BySegment: o.BySegment,
		Tariffs: o.Tariffs, Groups: o.Groups, Folders: o.Folders, Tags: o.Tags, SegmentStates: o.States, Annotations: o.Annotations, Now: o.Now, ExpiringWithin: o.ExpiringWithinSeconds,
		MadeBy: madeBy, PayersOf: payersOf, Status: in.Status, Provider: in.Provider, UserID: in.UserID, Before: page.before, Lim: page.fetch(),
	})
	if err != nil {
		return paymentsPage{}, err
	}
	found, next := cutRows(page, found, func(r db.ListOpenPaymentsRow) int64 { return r.Payment.ID })
	rows := make([]db.ListPaymentsRow, len(found))
	for i, r := range found {
		rows[i] = db.ListPaymentsRow(r)
	}
	return paymentsPage{rows: rows, next: next}, nil
}

func (h *handlers) openTopups(ctx context.Context, in *listTopupsInput, opens v3auth.ListFilter) (topupsPage, error) {
	page, err := addonPage(ctx, "list-topups", pageQuery{cursor: in.Cursor, limit: int(in.Limit)})
	if err != nil {
		return topupsPage{}, err
	}
	page = page.below(in.Before)
	o, madeBy, payersOf := h.openMoney(opens)
	found, err := h.d.Store.Q.ListOpenTopups(ctx, db.ListOpenTopupsParams{
		AllUsers: o.All, OwnIid: o.OwnIID, ContactsIid: o.ContactsIID, ContactsSince: o.ContactsSince, BySegment: o.BySegment,
		Tariffs: o.Tariffs, Groups: o.Groups, Folders: o.Folders, Tags: o.Tags, SegmentStates: o.States, Annotations: o.Annotations, Now: o.Now, ExpiringWithin: o.ExpiringWithinSeconds,
		MadeBy: madeBy, PayersOf: payersOf, Status: in.Status, Before: page.before, Lim: page.fetch(),
	})
	if err != nil {
		return topupsPage{}, err
	}
	found, next := cutRows(page, found, func(r db.ListOpenTopupsRow) int64 { return r.Topup.ID })
	rows := make([]db.ListTopupsRow, len(found))
	for i, r := range found {
		rows[i] = db.ListTopupsRow(r)
	}
	return topupsPage{rows: rows, next: next}, nil
}

func (h *handlers) openPromocodes(ctx context.Context, in *promoListInput, opens v3auth.ListFilter) (promoCodesPage, error) {
	page, err := addonPage(ctx, "list-promocodes", pageQuery{cursor: in.Cursor, limit: int(in.Limit), offset: int(in.Offset)})
	if err != nil {
		return promoCodesPage{}, err
	}
	found, err := h.d.Store.Q.ListOpenPromoCodes(ctx, db.ListOpenPromoCodesParams{Every: opens.All, MadeBy: opens.OwnIID, Before: page.before, Lim: page.fetch()})
	if err != nil {
		return promoCodesPage{}, err
	}
	rows, next := cutRows(page, found, func(p db.PromoCode) int64 { return p.ID })
	total, err := h.d.Store.Q.CountOpenPromoCodes(ctx, db.CountOpenPromoCodesParams{Every: opens.All, MadeBy: opens.OwnIID})
	return promoCodesPage{rows: rows, total: total, next: next}, err
}

func (h *handlers) openRedemptions(ctx context.Context, in *promoRedemptionsInput, q string, opens v3auth.ListFilter) (redemptionsPage, error) {
	page, err := addonPage(ctx, "list-promocode-redemptions", pageQuery{cursor: in.Cursor, limit: int(in.Limit), offset: int(in.Offset)})
	if err != nil {
		return redemptionsPage{}, err
	}
	found, err := h.d.Store.Q.ListOpenPromoRedemptions(ctx, db.ListOpenPromoRedemptionsParams{Every: opens.All, MadeBy: opens.OwnIID, Q: q, Before: page.before, Lim: page.fetch()})
	if err != nil {
		return redemptionsPage{}, err
	}
	found, next := cutRows(page, found, func(r db.ListOpenPromoRedemptionsRow) int64 { return r.ID })
	rows := make([]db.ListPromoRedemptionsWithCodeRow, len(found))
	for i, r := range found {
		rows[i] = db.ListPromoRedemptionsWithCodeRow(r)
	}
	total, err := h.d.Store.Q.CountOpenPromoRedemptions(ctx, db.CountOpenPromoRedemptionsParams{Every: opens.All, MadeBy: opens.OwnIID, Q: q})
	return redemptionsPage{rows: rows, total: total, next: next}, err
}

// ownPromoStats is promocode-stats of the codes the installation iid made.
func (h *handlers) ownPromoStats(ctx context.Context, iid string) (*promoStatsOutput, error) {
	st, err := h.d.Store.Q.OwnPromoStats(ctx, db.OwnPromoStatsParams{MadeBy: iid, Now: h.d.Now().Unix()})
	if err != nil {
		return nil, err
	}
	return &promoStatsOutput{Body: PromoStatsView(st)}, nil
}

// campaignsShown are the campaigns ctx's caller sees and what came of them since since: an addon
// without a grant of all gets those its installation made.
func (h *handlers) campaignsShown(ctx context.Context, since time.Time) ([]db.Campaign, map[int64]*domain.CampaignStats, error) {
	if seesWholeList(ctx) {
		rows, err := h.d.Store.Q.ListCampaigns(ctx)
		if err != nil {
			return nil, nil, err
		}
		stats, err := h.d.Campaigns.Stats(ctx, since)
		return rows, stats, err
	}
	opens, _ := v3auth.ListFilterOf(ctx)
	rows, err := h.d.Store.Q.ListOwnCampaigns(ctx, opens.OwnIID)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int64, len(rows))
	for i, c := range rows {
		ids[i] = c.ID
	}
	stats, err := h.d.Campaigns.StatsOf(ctx, ids, since)
	return rows, stats, err
}

// seesWholeList: the list ctx's caller asked for has every object there is, so the sums over all of
// them are the caller's to see.
func seesWholeList(ctx context.Context) bool {
	opens, addon := v3auth.ListFilterOf(ctx)
	return !addon || opens.All
}

// below is the page from below the id before as well, 0 for no such bound: the way the admin's
// lists of money are paged holds for an addon too.
func (p listPage) below(before int64) listPage {
	if before > 0 {
		p.before = min(p.before, before)
	}
	return p
}

// cutRows is cut of the rows read for the page p, id telling theirs.
func cutRows[R any](p listPage, rows []R, id func(R) int64) ([]R, *string) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = id(r)
	}
	kept, next := p.cut(ids)
	return rows[:len(kept)], next
}
