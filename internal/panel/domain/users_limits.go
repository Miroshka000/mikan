package domain

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/store/db"
)

// What a user may have: its limits and their bounds, and the limits and term a tariff gives.

// tariffTake is how takeTariff puts a user on a tariff.
type tariffTake struct {
	base time.Time // where the new term starts
	days int64     // the term on the tariff (termDays)
	// atMost bounds the term in days, as those an addon spent on it: by the billing day it may come to more.
	atMost sql.NullInt64
	// keepExtra: places bought on top stay with the term (a renewal of the same tariff that
	// pays for them again, billing.renewalExtra).
	keepExtra bool
	// turnOn: the subscription is turned on, one the admin switched off too (a payment's).
	turnOn bool
}

// takeTariff puts u on tariff t as of now, on q's transaction: the tariff's limits, device
// mode and server groups, a term of take.days from take.base up to the tariff's billing day
// (the user's own without one), and the places bought on top: with keepExtra they go on;
// otherwise those bought until a date still ahead stay until then and not into the new term
// (the maintenance takes them back, Devices.ExpireExtra), the rest go now. The traffic
// period is the caller's.
func takeTariff(ctx context.Context, q *db.Queries, u db.User, t db.Tariff, take tariffTake, now time.Time) (db.User, error) {
	billingDay := t.BillingDay
	if !billingDay.Valid {
		billingDay = u.BillingDay
	}
	var extra int64
	var until sql.NullInt64
	switch {
	case take.keepExtra && u.ExtraDevices > 0:
		extra = u.ExtraDevices
	case u.ExtraDevices > 0 && u.ExtraDevicesUntil.Valid && u.ExtraDevicesUntil.Int64 > now.Unix():
		extra, until = u.ExtraDevices, u.ExtraDevicesUntil
	}
	devices, ipLimit, err := applyTariffExtras(ctx, q, u, t, extra, until)
	if err != nil {
		return u, err
	}
	par := UserParams(u, now.Unix())
	if take.turnOn {
		par.Status = "active"
	}
	par.TariffID = sql.NullInt64{Int64: t.ID, Valid: true}
	par.TrafficLimit, par.DeviceLimit, par.SpeedLimit, par.ResetStrategy = t.TrafficLimit, devices, t.SpeedLimit, t.ResetStrategy
	par.IpLimit, par.Fup, par.Boost = ipLimit, sql.NullString{}, sql.NullString{}
	par.ExpiresAt, par.BillingDay = take.expiry(billingDay), billingDay
	u, err = q.UpdateUser(ctx, par)
	if err != nil {
		return u, err
	}
	if err := setDeviceMode(ctx, q, &u, t.DeviceMode, now.Unix()); err != nil {
		return u, err
	}
	return u, ApplyTariffPools(ctx, q, u.ID, t.ID)
}

// expiry is when the term ends, on billingDay when there is one; invalid: never.
func (take tariffTake) expiry(billingDay sql.NullInt64) sql.NullInt64 {
	ends := tariffExpiry(take.base, durationTariff{take.days, billingDay})
	if take.atMost.Valid {
		if most := expiry(take.base.Unix(), take.atMost.Int64); !ends.Valid || most.Int64 < ends.Int64 {
			return most
		}
	}
	return ends
}

// ErrBadBillingDay: a billing day is 1–31.
var ErrBadBillingDay = errors.New("bad_billing_day")

// MaxIPLimit bounds the concurrent IP limit alongside bound HWID devices.
const MaxIPLimit = 1000

// ErrBadIPLimit: a concurrent IP limit is 1–MaxIPLimit.
var ErrBadIPLimit = errors.New("bad_ip_limit")

// ValidIPLimit says whether n is a concurrent IP limit the panel takes.
func ValidIPLimit(n int64) bool { return n >= 1 && n <= MaxIPLimit }

// EffectiveIPLimit returns the concurrent IP cap enforced on nodes (0 = unlimited):
// in online mode device_limit caps concurrent IPs; in bound mode ip_limit does.
func EffectiveIPLimit(u db.User) int {
	if u.DeviceMode == DeviceModeOnline {
		if u.DeviceLimit.Valid {
			return int(u.DeviceLimit.Int64)
		}
		return 0
	}
	if u.IpLimit.Valid {
		return int(u.IpLimit.Int64)
	}
	return 0
}

// MaxSpeedLimit bounds a speed cap: 100 Gbit/s, past any server's port.
const MaxSpeedLimit = 100_000

// ErrBadSpeedLimit: a speed cap is 1–MaxSpeedLimit Mbit/s.
var ErrBadSpeedLimit = errors.New("bad_speed_limit")

// ValidSpeedLimit says whether mbps is a speed cap the panel takes.
func ValidSpeedLimit(mbps int64) bool { return mbps >= 1 && mbps <= MaxSpeedLimit }

// ValidResetStrategy says whether s is a reset the panel takes (model.NextReset): none,
// monthly on the billing day (the 1st without one), or every period of the user's days.
func ValidResetStrategy(s string) bool {
	switch s {
	case "none", "month_start", "period":
		return true
	}
	return false
}

// applyTariffExtras writes back u's extra_devices when they change and returns t's
// device_limit and ip_limit with those extra places added (unlimited stays NULL).
func applyTariffExtras(ctx context.Context, q *db.Queries, u db.User, t db.Tariff, extra int64, until sql.NullInt64) (sql.NullInt64, sql.NullInt64, error) {
	if extra != u.ExtraDevices || until != u.ExtraDevicesUntil {
		if err := q.SetUserExtraDevices(ctx, db.SetUserExtraDevicesParams{ExtraDevices: extra, Until: until, ID: u.ID}); err != nil {
			return sql.NullInt64{}, sql.NullInt64{}, err
		}
	}
	devices := t.DeviceLimit
	if devices.Valid {
		devices.Int64 += extra
	}
	ipLimit := t.IpLimit
	if ipLimit.Valid {
		ipLimit.Int64 += extra
	}
	return devices, ipLimit, nil
}

// patchTariff gives par the limits of tariff id and a term of it from now, and the user its
// pools; it returns the tariff so callers can apply its device mode and auto-boost.
func patchTariff(ctx context.Context, q *db.Queries, u db.User, tariffID, now int64, par *db.UpdateUserParams) (db.Tariff, error) {
	t, err := liveTariff(ctx, q, tariffID, false)
	if err != nil {
		return db.Tariff{}, err
	}
	var extra int64
	var until sql.NullInt64
	switch {
	case u.ExtraDevices > 0 && u.ExtraDevicesUntil.Valid && u.ExtraDevicesUntil.Int64 > now:
		extra, until = u.ExtraDevices, u.ExtraDevicesUntil
	case u.ExtraDevices > 0 && !u.ExtraDevicesUntil.Valid && u.TariffID.Valid && u.TariffID.Int64 == t.ID:
		// Places bought to keep on renewal have no expiry date; keep them when re-applying the same tariff.
		extra = u.ExtraDevices
	}
	devices, ipLimit, err := applyTariffExtras(ctx, q, u, t, extra, until)
	if err != nil {
		return db.Tariff{}, err
	}
	par.TariffID = sql.NullInt64{Int64: t.ID, Valid: true}
	par.TrafficLimit, par.DeviceLimit, par.ResetStrategy, par.BillingDay = t.TrafficLimit, devices, t.ResetStrategy, t.BillingDay
	par.SpeedLimit, par.IpLimit = t.SpeedLimit, ipLimit
	par.Fup, par.Boost = sql.NullString{}, sql.NullString{}
	par.ExpiresAt = tariffExpiry(time.Unix(now, 0), durationTariff{t.DurationDays, t.BillingDay})
	return t, ApplyTariffPools(ctx, q, u.ID, t.ID)
}

// patchTerms applies when the user's traffic is reset and the day its terms end on.
func patchTerms(par *db.UpdateUserParams, p Patch) error {
	if p.ResetStrategy != nil {
		if !ValidResetStrategy(*p.ResetStrategy) {
			return fieldErr("reset_strategy", "bad_reset_strategy")
		}
		par.ResetStrategy = *p.ResetStrategy
	}
	switch {
	case p.ClearBillingDay:
		par.BillingDay = sql.NullInt64{}
	case p.BillingDay != nil:
		if !ValidBillingDay(*p.BillingDay) {
			return ErrBadBillingDay
		}
		par.BillingDay = NullInt(p.BillingDay)
	}
	return nil
}

// patchLimits applies the user's traffic, device and speed limits and how its devices count;
// mode is the device mode so far, and the one after comes back.
func patchLimits(par *db.UpdateUserParams, p Patch, mode string) (string, error) {
	switch {
	case p.ClearTrafficLimit:
		par.TrafficLimit = sql.NullInt64{}
	case p.TrafficLimit != nil:
		par.TrafficLimit = NullInt(p.TrafficLimit)
	}
	switch {
	case p.ClearDeviceLimit:
		par.DeviceLimit = sql.NullInt64{}
	case p.DeviceLimit != nil:
		par.DeviceLimit = NullInt(p.DeviceLimit)
	}
	if p.DeviceMode != nil {
		if !ValidDeviceMode(*p.DeviceMode) {
			return "", fieldErr("device_mode", "bad_device_mode")
		}
		mode = *p.DeviceMode
	}
	switch {
	case p.ClearSpeedLimit:
		par.SpeedLimit = sql.NullInt64{}
	case p.SpeedLimit != nil:
		if !ValidSpeedLimit(*p.SpeedLimit) {
			return "", ErrBadSpeedLimit
		}
		par.SpeedLimit = NullInt(p.SpeedLimit)
	}
	if err := patchIPLimit(par, p); err != nil {
		return "", err
	}
	if err := patchSpeedPolicies(par, p); err != nil {
		return "", err
	}
	return mode, nil
}

func patchIPLimit(par *db.UpdateUserParams, p Patch) error {
	switch {
	case p.ClearIPLimit:
		par.IpLimit = sql.NullInt64{}
	case p.IPLimit != nil:
		if !ValidIPLimit(*p.IPLimit) {
			return ErrBadIPLimit
		}
		par.IpLimit = NullInt(p.IPLimit)
	}
	return nil
}

func patchSpeedPolicies(par *db.UpdateUserParams, p Patch) error {
	var baseSpeed *int64
	if par.SpeedLimit.Valid {
		v := par.SpeedLimit.Int64
		baseSpeed = &v
	}
	if err := patchUserPolicy(&par.Fup, p.FUP, baseSpeed, ValidateUserFUP); err != nil {
		return err
	}
	return patchUserPolicy(&par.Boost, p.Boost, baseSpeed, ValidateUserBoost)
}

func patchUserPolicy[T any](
	dst *sql.NullString,
	incoming *T,
	baseSpeed *int64,
	validate func(T, *int64) (sql.NullString, error),
) error {
	if incoming == nil {
		return nil
	}
	raw, err := validate(*incoming, baseSpeed)
	if err != nil {
		return err
	}
	*dst = raw
	return nil
}
