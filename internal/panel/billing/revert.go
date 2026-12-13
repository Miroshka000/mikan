package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// A refund takes back what the payment gave. Apply records, on the transaction that
// applies a tariff payment, what it changed (payments.revert); a refund undoes exactly
// that. A traffic reset (renew_resets_traffic) cannot be undone: the used counter stays
// at zero, as it would after any renewal.

const day = int64(24 * time.Hour / time.Second)

// boostSnap records the user's active speed boost before a payment overwrote it so a refund
// can restore it if still active.
type boostSnap struct {
	SpeedMbps      int64  `json:"speed_mbps"`
	Unlimited      bool   `json:"unlimited,omitempty"`
	ExpiresAt      *int64 `json:"expires_at,omitempty"`
	VolumeBytes    *int64 `json:"volume_bytes,omitempty"`
	RemainingBytes *int64 `json:"remaining_bytes,omitempty"`
	ExcludeFUP     bool   `json:"exclude_fup,omitempty"`
	Source         string `json:"source"`
	CreatedAt      int64  `json:"created_at"`
}

// limitsState holds limit fields added in 0.5.4.0; payments before 0.5.4.0 have none: the
// user keeps theirs (or, for an unchanged migrated bound payment, returns to the prior
// device_limit).
type limitsState struct {
	IPLimit        *int64     `json:"ip_limit"`
	FUP            *string    `json:"fup,omitempty"`
	Boost          *string    `json:"boost,omitempty"`
	ActiveBoost    *boostSnap `json:"active_boost,omitempty"`
	GrantedBoostAt *int64     `json:"granted_boost_at,omitempty"`
}

// userState is the part of a user a purchase changes.
type userState struct {
	Status        string       `json:"status"`
	TariffID      *int64       `json:"tariff_id"`
	TrafficLimit  *int64       `json:"traffic_limit"`
	DeviceLimit   *int64       `json:"device_limit"`
	SpeedLimit    *int64       `json:"speed_limit,omitempty"` // payments before speed caps have none: no cap then
	DeviceMode    string       `json:"device_mode,omitempty"` // payments before the modes have none: the user keeps theirs
	Limits        *limitsState `json:"limits,omitempty"`      // payments before 0.5.4.0 have none; see limitsState
	ResetStrategy string       `json:"reset_strategy"`
	BillingDay    *int64       `json:"billing_day"`
	ExpiresAt     *int64       `json:"expires_at"`
	// The places bought on top: payments before them have none, and the user keeps theirs.
	ExtraDevices      *int64 `json:"extra_devices,omitempty"`
	ExtraDevicesUntil *int64 `json:"extra_devices_until,omitempty"`
}

// revertInfo is payments.revert: the user the payment created, or the user before (Prior)
// and right after (Set) a renewal.
type revertInfo struct {
	Created bool       `json:"created,omitempty"`
	Prior   *userState `json:"prior,omitempty"`
	Set     *userState `json:"set,omitempty"`
}

func stateOf(u db.User) *userState {
	return &userState{Status: u.Status, TariffID: store.Int64Ptr(u.TariffID), TrafficLimit: store.Int64Ptr(u.TrafficLimit), DeviceLimit: store.Int64Ptr(u.DeviceLimit),
		SpeedLimit: store.Int64Ptr(u.SpeedLimit), DeviceMode: u.DeviceMode,
		Limits:        &limitsState{IPLimit: store.Int64Ptr(u.IpLimit), FUP: nullStrPtr(u.Fup), Boost: nullStrPtr(u.Boost)},
		ResetStrategy: u.ResetStrategy, BillingDay: store.Int64Ptr(u.BillingDay), ExpiresAt: store.Int64Ptr(u.ExpiresAt),
		ExtraDevices: &u.ExtraDevices, ExtraDevicesUntil: store.Int64Ptr(u.ExtraDevicesUntil)}
}

// sameOffer: the user still has the tariff and limits the payment set. The term and the
// status are the admin's to change, so they are not compared.
func (s *userState) sameOffer(u db.User) bool {
	o := stateOf(u)
	if s.Limits != nil && (!eqPtr(s.Limits.IPLimit, o.Limits.IPLimit) || !eqStrPtr(s.Limits.FUP, o.Limits.FUP) || !eqStrPtr(s.Limits.Boost, o.Limits.Boost)) {
		return false
	}
	return eqPtr(s.TariffID, o.TariffID) && eqPtr(s.TrafficLimit, o.TrafficLimit) && eqPtr(s.DeviceLimit, o.DeviceLimit) && eqPtr(s.SpeedLimit, o.SpeedLimit) && eqPtr(s.BillingDay, o.BillingDay) &&
		s.ResetStrategy == o.ResetStrategy && (s.DeviceMode == "" || s.DeviceMode == o.DeviceMode)
}

func eqPtr(a, b *int64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func eqStrPtr(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func nullStrPtr(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	v := s.String
	return &v
}

func toNullStr(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

// restorePreLimitsIP restores the migrated ip_limit for payments made before 0.5.4.0 when
// ip_limit still matches what migration 0103 gave the payment's applied state.
func restorePreLimitsIP(par *db.UpdateUserParams, u db.User, prior, set *userState) {
	priorMode := prior.DeviceMode
	if priorMode == "" {
		priorMode = u.DeviceMode
	}
	if priorMode == domain.DeviceModeOnline {
		return
	}
	setMode := set.DeviceMode
	if setMode == "" {
		setMode = u.DeviceMode
	}
	var migrated *int64
	if setMode != domain.DeviceModeOnline {
		migrated = set.DeviceLimit
	}
	if eqPtr(store.Int64Ptr(u.IpLimit), migrated) {
		par.IpLimit = domain.NullInt(prior.DeviceLimit)
	}
}

func boostSnapOf(b db.UserBoost) *boostSnap {
	return &boostSnap{
		SpeedMbps:      b.SpeedMbps,
		Unlimited:      b.Unlimited,
		ExpiresAt:      store.Int64Ptr(b.ExpiresAt),
		VolumeBytes:    store.Int64Ptr(b.VolumeBytes),
		RemainingBytes: store.Int64Ptr(b.RemainingBytes),
		ExcludeFUP:     b.ExcludeFup,
		Source:         b.Source,
		CreatedAt:      b.CreatedAt,
	}
}

func loadBoostSnap(ctx context.Context, q *db.Queries, userID int64) (*boostSnap, error) {
	b, err := q.GetUserBoost(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return boostSnapOf(b), nil
}

func sameBoostSnap(a, b *boostSnap) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	return a.SpeedMbps == b.SpeedMbps && a.Unlimited == b.Unlimited && a.ExcludeFUP == b.ExcludeFUP &&
		a.Source == b.Source && a.CreatedAt == b.CreatedAt &&
		eqPtr(a.ExpiresAt, b.ExpiresAt) && eqPtr(a.VolumeBytes, b.VolumeBytes) && eqPtr(a.RemainingBytes, b.RemainingBytes)
}

// purchaseRevert is what Apply records for a tariff payment: prior is the user before the
// purchase (hadPrior false: there was none, the payment created u); priorBoost and afterBoost
// capture any auto-boost the payment granted so a refund can undo only this payment's grant.
func purchaseRevert(created, hadPrior bool, prior, u db.User, priorBoost, afterBoost *boostSnap) string {
	// Set is kept for a created user too: a later renewal may build on that term.
	ri := revertInfo{Created: created, Set: stateOf(u)}
	if !created && hadPrior {
		ri.Prior = stateOf(prior)
	}
	if afterBoost != nil && afterBoost.Source == domain.BoostSourceTariff && !sameBoostSnap(priorBoost, afterBoost) {
		at := afterBoost.CreatedAt
		ri.Set.Limits.GrantedBoostAt = &at
		if ri.Prior != nil && priorBoost != nil {
			ri.Prior.Limits.ActiveBoost = priorBoost
		}
	}
	b, _ := json.Marshal(ri)
	return string(b)
}

// rollbackPaymentBoost undoes an auto-boost granted by this payment when it is still the
// user's active boost row, preserving unrelated manual grants or grants from later payments.
func rollbackPaymentBoost(ctx context.Context, q *db.Queries, userID int64, ri revertInfo, later, now int64) error {
	if later > 0 || ri.Set == nil || ri.Set.Limits == nil || ri.Set.Limits.GrantedBoostAt == nil {
		return nil
	}
	cur, err := q.GetUserBoost(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if cur.Source != domain.BoostSourceTariff || cur.CreatedAt != *ri.Set.Limits.GrantedBoostAt {
		return nil
	}
	if !ri.Created && ri.Prior != nil && ri.Prior.Limits != nil && ri.Prior.Limits.ActiveBoost != nil {
		pb := ri.Prior.Limits.ActiveBoost
		activeTime := pb.ExpiresAt == nil || *pb.ExpiresAt > now
		activeVol := pb.RemainingBytes == nil || *pb.RemainingBytes > 0
		if activeTime && activeVol {
			_, err = q.UpsertUserBoost(ctx, db.UpsertUserBoostParams{
				UserID: userID, SpeedMbps: pb.SpeedMbps, Unlimited: pb.Unlimited,
				ExpiresAt: domain.NullInt(pb.ExpiresAt), VolumeBytes: domain.NullInt(pb.VolumeBytes),
				RemainingBytes: domain.NullInt(pb.RemainingBytes), ExcludeFup: pb.ExcludeFUP,
				Source: pb.Source, CreatedAt: pb.CreatedAt,
			})
			return err
		}
	}
	_, err = q.DeleteUserBoost(ctx, userID)
	return err
}

// Reverted says what a refund took back, for the audit log and the buyer's message.
type Reverted struct {
	// Action: "grant" (the package's traffic removed), "disabled" (the subscription the
	// payment created turned off), "term" (the term the payment added taken back), "none".
	Action         string `json:"action"`
	TariffRestored bool   `json:"tariff_restored,omitempty"`
	PromoReleased  bool   `json:"promo_released,omitempty"`
	// Exact: taken back from what Apply recorded; false for a payment applied before that.
	Exact bool `json:"exact,omitempty"`
}

// takeBack undoes what the applied payment p gave, on q's transaction. u is the user
// after it (zero when the payment's subscription is gone).
func (s *Service) takeBack(ctx context.Context, q *db.Queries, p db.Payment) (rv Reverted, u db.User, err error) {
	rv.Action = "none"
	if s.d.Promo != nil {
		if rv.PromoReleased, err = s.d.Promo.ReleaseApplied(ctx, q, p.ID); err != nil {
			return rv, u, err
		}
	}
	if !p.UserID.Valid {
		return rv, u, nil
	}
	if u, err = q.GetUser(ctx, p.UserID.Int64); errors.Is(err, sql.ErrNoRows) {
		return rv, db.User{}, nil
	} else if err != nil {
		return rv, u, err
	}
	if p.Kind == KindDevice {
		// The place goes back; a subscription that has no bought place left keeps its own.
		taken, err := q.TakeUserExtraDevice(ctx, db.TakeUserExtraDeviceParams{UpdatedAt: s.d.Now().Unix(), ID: u.ID})
		if errors.Is(err, sql.ErrNoRows) {
			return rv, u, nil
		}
		if err != nil {
			return rv, u, err
		}
		rv.Action, u = "device", taken
		// The device bound on the place refunded goes with it: the money is back, the access
		// is not left behind.
		_, err = domain.TrimBound(ctx, q, u.ID, u.DeviceLimit, s.d.Now())
		return rv, u, err
	}
	if p.Kind == KindPackage {
		// The grant goes whole: what was used of it is already counted as used.
		n, err := q.DeleteGrantByPayment(ctx, sql.NullInt64{Int64: p.ID, Valid: true})
		if n > 0 {
			rv.Action = "grant"
		}
		return rv, u, err
	}
	// The tariff's gifts, and the traffic a renewal carried over from the period before, go
	// with the payment that gave them, whole like a package.
	if _, err := q.DeleteGrantByPayment(ctx, sql.NullInt64{Int64: p.ID, Valid: true}); err != nil {
		return rv, u, err
	}
	return s.takeBackTariff(ctx, q, p, u, rv)
}

func (s *Service) takeBackTariff(ctx context.Context, q *db.Queries, p db.Payment, u db.User, rv Reverted) (Reverted, db.User, error) {
	var ri revertInfo
	rv.Exact = p.Revert != "" && json.Unmarshal([]byte(p.Revert), &ri) == nil
	if !rv.Exact {
		// Applied before the snapshot existed: a new subscription is turned off, a renewal
		// loses the days of its term.
		ri = revertInfo{Created: p.Kind == "new" || p.Kind == KindTrial}
	}
	now := s.d.Now().Unix()
	// Payments after this one build on it: the subscription stays, only this term goes.
	later, err := q.CountLaterTariffPayments(ctx, db.CountLaterTariffPaymentsParams{UserID: p.UserID, ID: p.ID, AppliedAt: p.AppliedAt.Int64})
	if err != nil {
		return rv, u, err
	}
	par := domain.UserParams(u, now)
	if ri.Created && later == 0 {
		// Disabled, not deleted: the buyer's Telegram link and the subscription stay. A term
		// that waited for its first connection has nothing left to wait with.
		par.Status, par.ExpiresAt = "disabled", sql.NullInt64{Int64: now, Valid: true}
		rv.Action = "disabled"
		if u, err = q.UpdateUser(ctx, par); err != nil {
			return rv, u, err
		}
		if err := rollbackPaymentBoost(ctx, q, u.ID, ri, later, now); err != nil {
			return rv, u, err
		}
		return rv, u, domain.EndWaitOn(ctx, q, u.ID)
	}
	days, err := s.termOf(ctx, q, p)
	if err != nil {
		return rv, u, err
	}
	par.ExpiresAt = rolledBack(u.ExpiresAt, ri, p.AppliedAt.Int64, days, now)
	rv.Action = "term"
	var restoreTariff int64
	if ri.Prior != nil && ri.Set != nil && later == 0 && ri.Set.sameOffer(u) && u.Status == ri.Set.Status {
		// Nothing changed the offer since: the prior tariff, limits and status come back.
		ok, err := s.tariffExists(ctx, q, ri.Prior.TariffID)
		if err != nil {
			return rv, u, err
		}
		if ok {
			par.Status, par.TariffID, par.TrafficLimit, par.DeviceLimit = ri.Prior.Status, domain.NullInt(ri.Prior.TariffID), domain.NullInt(ri.Prior.TrafficLimit), domain.NullInt(ri.Prior.DeviceLimit)
			par.ResetStrategy, par.BillingDay, par.SpeedLimit = ri.Prior.ResetStrategy, domain.NullInt(ri.Prior.BillingDay), domain.NullInt(ri.Prior.SpeedLimit)
			if ri.Prior.Limits != nil {
				par.IpLimit, par.Fup, par.Boost = domain.NullInt(ri.Prior.Limits.IPLimit), toNullStr(ri.Prior.Limits.FUP), toNullStr(ri.Prior.Limits.Boost)
			} else {
				restorePreLimitsIP(&par, u, ri.Prior, ri.Set)
			}
			rv.TariffRestored = true
			if ri.Prior.TariffID != nil {
				restoreTariff = *ri.Prior.TariffID
			}
		}
	}
	if u, err = q.UpdateUser(ctx, par); err != nil {
		return rv, u, err
	}
	if rv.TariffRestored && ri.Prior.ExtraDevices != nil && (*ri.Prior.ExtraDevices != u.ExtraDevices || !eqPtr(ri.Prior.ExtraDevicesUntil, store.Int64Ptr(u.ExtraDevicesUntil))) {
		// The places bought come back with the limit that counts them.
		if err = q.SetUserExtraDevices(ctx, db.SetUserExtraDevicesParams{ExtraDevices: *ri.Prior.ExtraDevices, Until: domain.NullInt(ri.Prior.ExtraDevicesUntil), ID: u.ID}); err != nil {
			return rv, u, err
		}
		u.ExtraDevices, u.ExtraDevicesUntil = *ri.Prior.ExtraDevices, domain.NullInt(ri.Prior.ExtraDevicesUntil)
	}
	if rv.TariffRestored && ri.Prior.DeviceMode != "" && u.DeviceMode != ri.Prior.DeviceMode {
		// The mode comes back with the limit it counts.
		if err = q.SetUserDeviceMode(ctx, db.SetUserDeviceModeParams{DeviceMode: ri.Prior.DeviceMode, UpdatedAt: now, ID: u.ID}); err != nil {
			return rv, u, err
		}
		u.DeviceMode = ri.Prior.DeviceMode
	}
	if err := rollbackPaymentBoost(ctx, q, u.ID, ri, later, now); err != nil {
		return rv, u, err
	}
	switch {
	case !rv.TariffRestored:
	case restoreTariff != 0:
		err = domain.ApplyTariffPools(ctx, q, u.ID, restoreTariff)
	default:
		if err = q.ResetUserPoolModes(ctx, u.ID); err == nil {
			err = domain.GroupGrantsToMain(ctx, q, u.ID)
		}
	}
	return rv, u, err
}

func (s *Service) tariffExists(ctx context.Context, q *db.Queries, id *int64) (bool, error) {
	if id == nil {
		return true, nil
	}
	if _, err := q.GetTariff(ctx, *id); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// termOf is the days of the term the payment bought, as bought.
func (s *Service) termOf(ctx context.Context, q *db.Queries, p db.Payment) (int64, error) {
	if p.TermDays.Valid {
		return p.TermDays.Int64, nil
	}
	if !p.TariffID.Valid {
		return 0, nil
	}
	t, err := q.GetTariff(ctx, p.TariffID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return t.DurationDays, err
}

// rolledBack is the end of the user's access (cur) with the term the payment added taken
// back: what it added is its end minus the later of the old end and its time (just its
// time when there was no old end, or it was unlimited). Never below now: access that would
// end earlier ends now. Unlimited (null) ends are left alone when the term cannot be worked
// out. days is the payment's term, used when nothing was recorded.
//
// When a payment or an edit came after this one, the added span is subtracted in seconds.
// For a term counted in months (billing_day) that is an approximation: the later payment
// may have counted its months from a different day.
func rolledBack(cur sql.NullInt64, ri revertInfo, appliedAt, days, now int64) sql.NullInt64 {
	var next sql.NullInt64
	switch {
	case ri.Set != nil:
		set := domain.NullInt(ri.Set.ExpiresAt)
		base := appliedAt
		if ri.Prior != nil && ri.Prior.ExpiresAt != nil {
			base = max(*ri.Prior.ExpiresAt, appliedAt)
		}
		switch {
		case cur == set && ri.Prior != nil && ri.Prior.ExpiresAt == nil:
			// Unlimited before: unlimited again.
		case cur == set && ri.Prior != nil && !set.Valid:
			// The payment made it unlimited: the old end comes back as it was.
			next = domain.NullInt(ri.Prior.ExpiresAt)
		case cur == set && ri.Prior != nil:
			next = sql.NullInt64{Int64: base, Valid: true}
		case !cur.Valid || !set.Valid:
			return cur
		default:
			next = sql.NullInt64{Int64: cur.Int64 - (set.Int64 - base), Valid: true}
		}
	case cur.Valid && days > 0:
		next = sql.NullInt64{Int64: cur.Int64 - days*day, Valid: true}
	default:
		return cur
	}
	if next.Valid && next.Int64 < now {
		// Already over stays as it is; otherwise it ends now.
		if cur.Valid && cur.Int64 < now {
			return cur
		}
		next.Int64 = now
	}
	return next
}

// refunded records a refunded payment: it is marked refunded and what it gave is taken
// back on one transaction, so a second call for the same refund (the admin's button and
// Telegram's update about it) finds it done and changes nothing.
func (s *Service) refunded(ctx context.Context, id int64) (Reverted, error) {
	var (
		p          db.Payment
		u          db.User
		rv         Reverted
		done, open bool
	)
	err := s.d.Store.Tx(ctx, func(q *db.Queries) error {
		// A conflict runs this again: nothing from an attempt that rolled back may stay.
		p, u, rv, done, open = db.Payment{}, db.User{}, Reverted{Action: "none"}, false, false
		var err error
		if p, err = q.GetPayment(ctx, id); err != nil {
			return err
		}
		at := sql.NullInt64{Int64: s.d.Now().Unix(), Valid: true}
		switch p.Status {
		case PaymentApplied:
			n, err := q.MarkPaymentRefunded(ctx, db.MarkPaymentRefundedParams{RefundedAt: at, ID: id})
			if err != nil || n != 1 {
				return err
			}
			done = true
			if err := refundToBalance(ctx, q, p, at.Int64); err != nil {
				return err
			}
			if rv, u, err = s.takeBack(ctx, q, p); err != nil {
				return err
			}
			return emitPayment(ctx, q, s.d.Now(), events.PaymentRefunded, p, u.ID, false, rv.Action == "disabled")
		case PaymentPending, PaymentExpired, PaymentPaid, PaymentFailed:
			// Refunded before it was applied: it never will be.
			n, err := q.MarkLatePromoRefunded(ctx, db.MarkLatePromoRefundedParams{RefundedAt: at, ID: id})
			open = n == 1
			if err != nil || !open {
				return err
			}
			if err := refundToBalance(ctx, q, p, at.Int64); err != nil {
				return err
			}
			// Still a refund the addons count: told once, in the transaction of the change.
			return emitPayment(ctx, q, s.d.Now(), events.PaymentRefunded, p, 0, false, false)
		}
		return nil
	})
	if err != nil {
		return Reverted{}, err
	}
	if open {
		s.d.Events.Kick()
	}
	if open && s.d.Promo != nil {
		if err := s.d.Promo.ReleasePayment(ctx, id); err != nil {
			s.d.Log.Warn("billing: release promo of a refunded payment", "payment", id, "err", err)
		}
	}
	if !done {
		return rv, nil
	}
	s.d.Events.Kick()
	s.d.Users.Changed()
	s.d.Log.Info("billing: refunded", "payment", id, "action", rv.Action, "exact", rv.Exact)
	return rv, nil
}

// Refund returns a payment to the buyer and takes back what it gave (revert.go): Stars
// through Telegram, the balance onto the balance, an adapter's payment through the adapter
// when it can refund (else ErrNotRefunable: the admin refunds in the dashboard and marks it,
// RefundedByHand). A failure after the money went back leaves the payment applied:
// refunding again finishes it, Telegram and the adapters answer a repeated refund as done. A payment paid but never applied (its subscription
// or package deleted since the invoice) is refunded too: it gave nothing to take back.
func (s *Service) Refund(ctx context.Context, id int64) (Reverted, error) {
	p, err := s.d.Store.Q.GetPayment(ctx, id)
	if err != nil {
		return Reverted{}, err
	}
	if p.Provider != Stars && p.Provider != Balance && model.AddonID(p.Provider) == "" || p.Status != PaymentApplied && p.Status != PaymentPaid || !p.ExternalID.Valid {
		return Reverted{}, ErrNotRefunable
	}
	if p.Provider == Balance {
		// The money goes back on the balance, on the transaction of the refund (refunded).
		return s.refunded(ctx, id)
	}
	if model.AddonID(p.Provider) != "" {
		// An adapter that can give money back does, with a key of its own per payment so a
		// retry does not refund twice; one that cannot leaves it to the admin's dashboard
		// (RefundedByHand).
		if err := s.validatePromoProvider(ctx, p.Provider); errors.Is(err, promo.ErrRefundUnsupported) {
			return Reverted{}, ErrNotRefunable
		} else if err != nil {
			return Reverted{}, err
		}
		if err := s.refundCharge(ctx, p, p.ExternalID.String, "mikan-refund-"+strconv.FormatInt(p.ID, 10)); err != nil {
			return Reverted{}, err
		}
		rv, err := s.refunded(ctx, id)
		if err != nil {
			return Reverted{}, fmt.Errorf("%w: %w", ErrRefundNotApplied, err)
		}
		return rv, nil
	}
	tg := s.telegram()
	if tg == nil {
		return Reverted{}, ErrProviderOff
	}
	if err := tg.RefundStars(ctx, p.TgID, p.ExternalID.String); err != nil {
		return Reverted{}, err
	}
	rv, err := s.refunded(ctx, id)
	if err != nil {
		return Reverted{}, fmt.Errorf("%w: %w", ErrRefundNotApplied, err)
	}
	return rv, nil
}

// StarsRefunded takes Telegram's word that a Stars payment was refunded (refunded_payment:
// the buyer asked Telegram, or the refund above came back as an update). A charge that is
// not a payment of ours, or one already refunded, changes nothing.
func (s *Service) StarsRefunded(ctx context.Context, tgID int64, chargeID string) error {
	p, err := s.d.Store.Q.GetPaymentByExternal(ctx, db.GetPaymentByExternalParams{Provider: Stars, ExternalID: sql.NullString{String: chargeID, Valid: chargeID != ""}})
	if errors.Is(err, sql.ErrNoRows) || err == nil && p.TgID != tgID {
		s.d.Log.Warn("billing: stars refund does not match a payment", "tg", tgID)
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.refunded(ctx, p.ID)
	return err
}
