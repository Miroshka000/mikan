package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

// Fair Usage Policy (FUP) bounds and defaults.
const (
	FUPMinWindowMinutes   = 5
	FUPMaxWindowMinutes   = 1440
	FUPDefaultWindow      = 60
	FUPMinHysteresisPct   = 50
	FUPMaxHysteresisPct   = 100
	FUPDefaultHysteresis  = 80
	FUPMaxCooldownMinutes = 1440
	FUPDefaultCooldown    = 5
	FUPMaxTiers           = 10
)

// FUP traffic accounting scopes.
const (
	FUPScopeAll  = "all"
	FUPScopeMain = "main"
)

// Per-client policy override modes (shared by FUP and auto-boost).
const (
	PolicyModeInherit = "inherit"
	PolicyModeOff     = "off"
	PolicyModeCustom  = "custom"
)

// Speed boost bounds, sources and tariff auto-grant triggers.
const (
	BoostMaxDurationMin = 525600 // 365 days

	BoostSourceTariff = "tariff"
	BoostSourceManual = "manual"

	BoostTriggerCreate = "create"
	BoostTriggerRenew  = "renew"
	BoostTriggerSwitch = "switch"
	BoostTriggerReset  = "reset"
)

// FUPTier is one Fair Usage Policy step: once sliding-window usage reaches
// ThresholdBytes, the user's speed is capped at SpeedMbps.
type FUPTier struct {
	ThresholdBytes int64 `json:"threshold_bytes" minimum:"1" doc:"Порог расхода за скользящее окно (байты)"`
	SpeedMbps      int64 `json:"speed_mbps" minimum:"1" maximum:"100000" doc:"Скорость на этой ступени (Мбит/с)"`
}

// FUPConfig configures Fair Usage Policy throttling on a tariff or a client override.
type FUPConfig struct {
	WindowMinutes     int       `json:"window_minutes,omitempty" minimum:"5" maximum:"1440" doc:"Скользящее окно оценки расхода в минутах (5–1440, по умолчанию 60)"`
	Tiers             []FUPTier `json:"tiers" minItems:"1" maxItems:"10" doc:"Ступени снижения скорости по возрастанию порога"`
	HysteresisPercent int       `json:"hysteresis_percent,omitempty" minimum:"50" maximum:"100" doc:"Процент порога, на уровне или ниже которого ступень снимается (50–100, по умолчанию 80; при 100 — строго ниже порога)"`
	CooldownMinutes   *int      `json:"cooldown_minutes,omitempty" minimum:"0" maximum:"1440" doc:"Минимальное время удержания ступени перед возвратом (минуты, по умолчанию 5; 0 — без задержки)"`
	Scope             string    `json:"scope,omitempty" enum:"all,main" doc:"Учитываемый трафик: all — весь, main — только основной без отдельных пулов"`
}

// Cooldown returns the effective cooldown in minutes (default 5 when omitted).
func (c FUPConfig) Cooldown() int {
	if c.CooldownMinutes == nil {
		return FUPDefaultCooldown
	}
	return *c.CooldownMinutes
}

// Normalized fills default values for optional FUPConfig fields.
func (c FUPConfig) Normalized() FUPConfig {
	if c.WindowMinutes == 0 {
		c.WindowMinutes = FUPDefaultWindow
	}
	if c.HysteresisPercent == 0 {
		c.HysteresisPercent = FUPDefaultHysteresis
	}
	if c.CooldownMinutes == nil {
		v := FUPDefaultCooldown
		c.CooldownMinutes = &v
	} else {
		v := *c.CooldownMinutes
		c.CooldownMinutes = &v
	}
	if c.Scope == "" {
		c.Scope = FUPScopeAll
	}
	return c
}

// ValidateFUP checks a FUPConfig against an optional base speed shelf (nil = unlimited).
func ValidateFUP(c FUPConfig, baseSpeed *int64) (FUPConfig, error) {
	c = c.Normalized()
	if c.WindowMinutes < FUPMinWindowMinutes || c.WindowMinutes > FUPMaxWindowMinutes {
		return c, fieldErr("fup.window_minutes", "bad_fup_window")
	}
	if c.HysteresisPercent < FUPMinHysteresisPct || c.HysteresisPercent > FUPMaxHysteresisPct {
		return c, fieldErr("fup.hysteresis_percent", "bad_fup_hysteresis")
	}
	if cd := c.Cooldown(); cd < 0 || cd > FUPMaxCooldownMinutes {
		return c, fieldErr("fup.cooldown_minutes", "bad_fup_cooldown")
	}
	if c.Scope != FUPScopeAll && c.Scope != FUPScopeMain {
		return c, fieldErr("fup.scope", "bad_fup_scope")
	}
	if len(c.Tiers) == 0 || len(c.Tiers) > FUPMaxTiers {
		return c, fieldErr("fup.tiers", "bad_fup_tiers")
	}
	for i, tier := range c.Tiers {
		if err := validateFUPTier(c.Tiers, i, tier, baseSpeed); err != nil {
			return c, err
		}
	}
	return c, nil
}

func validateFUPTier(tiers []FUPTier, i int, tier FUPTier, baseSpeed *int64) error {
	if tier.ThresholdBytes < 1 || tier.ThresholdBytes > MaxGrantBytes {
		return fieldErr("fup.tiers", "bad_fup_threshold")
	}
	if !ValidSpeedLimit(tier.SpeedMbps) {
		return fieldErr("fup.tiers", "bad_fup_speed")
	}
	if baseSpeed != nil && tier.SpeedMbps >= *baseSpeed {
		return fieldErr("fup.tiers", "fup_speed_not_below_base")
	}
	if i > 0 {
		if tier.ThresholdBytes <= tiers[i-1].ThresholdBytes {
			return fieldErr("fup.tiers", "fup_thresholds_not_ascending")
		}
		if tier.SpeedMbps >= tiers[i-1].SpeedMbps {
			return fieldErr("fup.tiers", "fup_speeds_not_descending")
		}
	}
	return nil
}

// UserFUPConfig is a client's FUP policy override: inherit from tariff, disable, or custom.
type UserFUPConfig struct {
	Mode string     `json:"mode" enum:"inherit,off,custom" doc:"inherit — как у тарифа, off — отключён для клиента, custom — своя настройка"`
	FUP  *FUPConfig `json:"fup,omitempty" doc:"Своя конфигурация FUP (только при mode=custom)"`
}

func validateUserPolicyOverride[T any](
	mode string, cfg *T, baseSpeed *int64,
	field, missingCode, badModeCode string,
	validate func(T, *int64) (T, error),
	wrap func(string, *T) any,
) (sql.NullString, error) {
	switch mode {
	case "", PolicyModeInherit:
		return sql.NullString{}, nil
	case PolicyModeOff:
		b, err := json.Marshal(wrap(PolicyModeOff, nil))
		return sql.NullString{String: string(b), Valid: err == nil}, err
	case PolicyModeCustom:
		if cfg == nil {
			return sql.NullString{}, fieldErr(field, missingCode)
		}
		norm, err := validate(*cfg, baseSpeed)
		if err != nil {
			return sql.NullString{}, err
		}
		b, err := json.Marshal(wrap(PolicyModeCustom, &norm))
		return sql.NullString{String: string(b), Valid: err == nil}, err
	default:
		return sql.NullString{}, fieldErr(field+".mode", badModeCode)
	}
}

// ValidateUserFUP validates a per-client FUP override and returns its DB JSON (NULL means inherit).
func ValidateUserFUP(u UserFUPConfig, baseSpeed *int64) (sql.NullString, error) {
	return validateUserPolicyOverride(
		u.Mode, u.FUP, baseSpeed,
		"fup", "fup_custom_missing", "bad_fup_mode",
		ValidateFUP,
		func(mode string, cfg *FUPConfig) any { return UserFUPConfig{Mode: mode, FUP: cfg} },
	)
}

// BoostTriggers controls which lifecycle events automatically grant a tariff boost.
type BoostTriggers struct {
	OnCreate bool `json:"on_create,omitempty" doc:"Выдавать при создании подписки"`
	OnRenew  bool `json:"on_renew,omitempty" doc:"Выдавать при продлении подписки"`
	OnSwitch bool `json:"on_switch,omitempty" doc:"Выдавать при смене тарифа"`
	OnReset  bool `json:"on_reset,omitempty" doc:"Выдавать при сбросе периода трафика"`
}

// Any says whether at least one trigger is enabled.
func (t BoostTriggers) Any() bool { return t.OnCreate || t.OnRenew || t.OnSwitch || t.OnReset }

// Matches says whether trigger name is enabled.
func (t BoostTriggers) Matches(trigger string) bool {
	switch trigger {
	case BoostTriggerCreate:
		return t.OnCreate
	case BoostTriggerRenew:
		return t.OnRenew
	case BoostTriggerSwitch:
		return t.OnSwitch
	case BoostTriggerReset:
		return t.OnReset
	}
	return false
}

// TariffBoostConfig configures automatic speed boost on a tariff or client override.
type TariffBoostConfig struct {
	SpeedMbps       int64         `json:"speed_mbps,omitempty" minimum:"0" maximum:"100000" doc:"Скорость буста, Мбит/с (0 при unlimited=true)"`
	Unlimited       bool          `json:"unlimited,omitempty" doc:"Без ограничения скорости на время буста"`
	DurationMinutes int64         `json:"duration_minutes,omitempty" minimum:"0" maximum:"525600" doc:"Длительность буста в минутах (0 — без лимита по времени)"`
	VolumeBytes     int64         `json:"volume_bytes,omitempty" minimum:"0" doc:"Лимит объёма буста в байтах (0 — без лимита по объёму)"`
	ExcludeFUP      bool          `json:"exclude_fup,omitempty" doc:"Не учитывать трафик буста в скользящем окне FUP"`
	Triggers        BoostTriggers `json:"triggers" doc:"События автоматической выдачи буста"`
}

// ValidateTariffBoost checks a tariff auto-boost configuration against baseSpeed (nil = unlimited).
func ValidateTariffBoost(c TariffBoostConfig, baseSpeed *int64) (TariffBoostConfig, error) {
	if err := validateBoostSpeed(c.SpeedMbps, c.Unlimited, baseSpeed, "boost"); err != nil {
		return c, err
	}
	if c.Unlimited {
		c.SpeedMbps = 0
	}
	if c.DurationMinutes < 0 || c.DurationMinutes > BoostMaxDurationMin {
		return c, fieldErr("boost.duration_minutes", "bad_boost_duration")
	}
	if c.VolumeBytes < 0 || c.VolumeBytes > MaxGrantBytes {
		return c, fieldErr("boost.volume_bytes", "bad_boost_volume")
	}
	if c.DurationMinutes == 0 && c.VolumeBytes == 0 {
		return c, fieldErr("boost", "boost_needs_bound")
	}
	if !c.Triggers.Any() {
		return c, fieldErr("boost.triggers", "boost_needs_trigger")
	}
	return c, nil
}

func validateBoostSpeed(speed int64, unlimited bool, baseSpeed *int64, prefix string) error {
	if unlimited {
		return nil
	}
	field := "speed_mbps"
	if prefix != "" {
		field = prefix + ".speed_mbps"
	}
	if !ValidSpeedLimit(speed) {
		return fieldErr(field, "bad_boost_speed")
	}
	// No speed limit is already the fastest possible base; a finite boost cannot exceed it.
	if baseSpeed == nil || speed <= *baseSpeed {
		return fieldErr(field, "boost_speed_not_above_base")
	}
	return nil
}

// UserBoostConfig is a client's override for automatic boost rules.
type UserBoostConfig struct {
	Mode  string             `json:"mode" enum:"inherit,off,custom" doc:"inherit — как у тарифа, off — автобуст отключён, custom — свои правила автобуста"`
	Boost *TariffBoostConfig `json:"boost,omitempty" doc:"Своя конфигурация автобуста (только при mode=custom)"`
}

// ValidateUserBoost validates a per-client auto-boost override and returns its DB JSON (NULL means inherit).
func ValidateUserBoost(u UserBoostConfig, baseSpeed *int64) (sql.NullString, error) {
	return validateUserPolicyOverride(
		u.Mode, u.Boost, baseSpeed,
		"boost", "boost_custom_missing", "bad_boost_mode",
		ValidateTariffBoost,
		func(mode string, cfg *TariffBoostConfig) any { return UserBoostConfig{Mode: mode, Boost: cfg} },
	)
}

// EncodeFUP marshals a validated tariff FUPConfig to JSONB NullString.
func EncodeFUP(c *FUPConfig) (sql.NullString, error) {
	if c == nil {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(c.Normalized())
	return sql.NullString{String: string(b), Valid: err == nil}, err
}

// DecodeFUP parses a tariff FUPConfig from JSONB NullString; nil when unset or malformed.
func DecodeFUP(raw sql.NullString) *FUPConfig {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	var c FUPConfig
	if json.Unmarshal([]byte(raw.String), &c) != nil || len(c.Tiers) == 0 {
		return nil
	}
	c = c.Normalized()
	return &c
}

// DecodeUserFUP parses a client's FUP override; returns mode=inherit when unset.
func DecodeUserFUP(raw sql.NullString) UserFUPConfig {
	if !raw.Valid || raw.String == "" {
		return UserFUPConfig{Mode: PolicyModeInherit}
	}
	var c UserFUPConfig
	if json.Unmarshal([]byte(raw.String), &c) != nil {
		return UserFUPConfig{Mode: PolicyModeInherit}
	}
	if c.Mode == PolicyModeCustom && c.FUP != nil {
		norm := c.FUP.Normalized()
		c.FUP = &norm
		return c
	}
	if c.Mode == PolicyModeOff {
		return UserFUPConfig{Mode: PolicyModeOff}
	}
	return UserFUPConfig{Mode: PolicyModeInherit}
}

// EncodeTariffBoost marshals a validated TariffBoostConfig to JSONB NullString.
func EncodeTariffBoost(c *TariffBoostConfig) (sql.NullString, error) {
	if c == nil {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(c)
	return sql.NullString{String: string(b), Valid: err == nil}, err
}

// DecodeTariffBoost parses a TariffBoostConfig from JSONB NullString; nil when unset.
func DecodeTariffBoost(raw sql.NullString) *TariffBoostConfig {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	var c TariffBoostConfig
	if json.Unmarshal([]byte(raw.String), &c) != nil {
		return nil
	}
	return &c
}

// DecodeUserBoost parses a client's auto-boost override; returns mode=inherit when unset.
func DecodeUserBoost(raw sql.NullString) UserBoostConfig {
	if !raw.Valid || raw.String == "" {
		return UserBoostConfig{Mode: PolicyModeInherit}
	}
	var c UserBoostConfig
	if json.Unmarshal([]byte(raw.String), &c) != nil {
		return UserBoostConfig{Mode: PolicyModeInherit}
	}
	if c.Mode == PolicyModeCustom && c.Boost != nil {
		return c
	}
	if c.Mode == PolicyModeOff {
		return UserBoostConfig{Mode: PolicyModeOff}
	}
	return UserBoostConfig{Mode: PolicyModeInherit}
}

// EffectiveFUP resolves the FUPConfig that applies to user u given its tariff's FUPConfig.
func EffectiveFUP(u db.User, tariffFUP *FUPConfig) *FUPConfig {
	ov := DecodeUserFUP(u.Fup)
	switch ov.Mode {
	case PolicyModeOff:
		return nil
	case PolicyModeCustom:
		return ov.FUP
	default:
		return tariffFUP
	}
}

// EffectiveAutoBoost resolves the TariffBoostConfig for user u given its tariff's config.
func EffectiveAutoBoost(u db.User, tariffBoost *TariffBoostConfig) *TariffBoostConfig {
	return effectiveAutoBoostRaw(u.Boost, tariffBoost)
}

func effectiveAutoBoostRaw(userBoost sql.NullString, tariffBoost *TariffBoostConfig) *TariffBoostConfig {
	ov := DecodeUserBoost(userBoost)
	switch ov.Mode {
	case PolicyModeOff:
		return nil
	case PolicyModeCustom:
		return ov.Boost
	default:
		return tariffBoost
	}
}

// BoostActive reports whether an active boost row still holds at now.
func BoostActive(b db.UserBoost, now time.Time) bool {
	if b.ExpiresAt.Valid && now.Unix() >= b.ExpiresAt.Int64 {
		return false
	}
	if b.RemainingBytes.Valid && b.RemainingBytes.Int64 <= 0 {
		return false
	}
	return true
}

// BoostGrantInput is an admin manually granting a speed boost to a user.
type BoostGrantInput struct {
	SpeedMbps       int64
	Unlimited       bool
	DurationMinutes *int64
	ExpiresAt       *time.Time
	VolumeBytes     *int64
	ExcludeFUP      bool
}

// GrantBoost grants or replaces an active manual speed boost for userID, from the admin or from
// the addon that acts in ctx.
func (s *Users) GrantBoost(ctx context.Context, userID int64, in BoostGrantInput) (db.UserBoost, error) {
	var out db.UserBoost
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		u, err := q.GetUser(ctx, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := s.now()
		params, err := buildManualBoostParams(u, in, now)
		if err != nil {
			return err
		}
		var given events.Granted
		if byAddon(ctx) {
			if given.Bytes, err = boostGranted(ctx, in); err != nil {
				return err
			}
		}
		if out, err = q.UpsertUserBoost(ctx, params); err != nil {
			return err
		}
		return toldGranted(ctx, q, now, userID, given)
	})
	if err == nil {
		s.Changed()
	}
	return out, err
}

func buildManualBoostParams(u db.User, in BoostGrantInput, now time.Time) (db.UpsertUserBoostParams, error) {
	var baseSpeed *int64
	if u.SpeedLimit.Valid {
		v := u.SpeedLimit.Int64
		baseSpeed = &v
	}
	if err := validateBoostSpeed(in.SpeedMbps, in.Unlimited, baseSpeed, ""); err != nil {
		return db.UpsertUserBoostParams{}, err
	}
	speed := in.SpeedMbps
	if in.Unlimited {
		speed = 0
	}
	expires, err := boostExpiry(in.DurationMinutes, in.ExpiresAt, now)
	if err != nil {
		return db.UpsertUserBoostParams{}, err
	}
	var vol sql.NullInt64
	if in.VolumeBytes != nil && *in.VolumeBytes > 0 {
		if *in.VolumeBytes > MaxGrantBytes {
			return db.UpsertUserBoostParams{}, fieldErr("volume_bytes", "bad_boost_volume")
		}
		vol = sql.NullInt64{Int64: *in.VolumeBytes, Valid: true}
	} else if in.VolumeBytes != nil && *in.VolumeBytes < 0 {
		return db.UpsertUserBoostParams{}, fieldErr("volume_bytes", "bad_boost_volume")
	}
	if !expires.Valid && !vol.Valid {
		return db.UpsertUserBoostParams{}, fieldErr("boost", "boost_needs_bound")
	}
	return db.UpsertUserBoostParams{
		UserID: u.ID, SpeedMbps: speed, Unlimited: in.Unlimited,
		ExpiresAt: expires, VolumeBytes: vol, RemainingBytes: vol,
		ExcludeFup: in.ExcludeFUP, Source: BoostSourceManual, CreatedAt: now.Unix(),
	}, nil
}

func boostExpiry(durMin *int64, expiresAt *time.Time, now time.Time) (sql.NullInt64, error) {
	if durMin != nil && expiresAt != nil {
		return sql.NullInt64{}, fieldErr("expires_at", "boost_time_conflict")
	}
	if durMin != nil {
		if *durMin < 1 || *durMin > BoostMaxDurationMin {
			return sql.NullInt64{}, fieldErr("duration_minutes", "bad_boost_duration")
		}
		return sql.NullInt64{Int64: now.Add(time.Duration(*durMin) * time.Minute).Unix(), Valid: true}, nil
	}
	if expiresAt != nil {
		if !expiresAt.After(now) {
			return sql.NullInt64{}, fieldErr("expires_at", "boost_expired")
		}
		return sql.NullInt64{Int64: expiresAt.Unix(), Valid: true}, nil
	}
	return sql.NullInt64{}, nil
}

// RevokeBoost removes an active boost from userID early.
func (s *Users) RevokeBoost(ctx context.Context, userID int64) (bool, error) {
	var removed bool
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetUser(ctx, userID); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		n, err := q.DeleteUserBoost(ctx, userID)
		removed = n > 0
		return err
	})
	if err == nil && removed {
		s.changes.PoliciesChanged()
	}
	return removed, err
}

func autoBoostSpec(cfg *TariffBoostConfig, speedLimit sql.NullInt64, trigger string, now time.Time) (speed int64, expires, vol sql.NullInt64, ok bool) {
	if cfg == nil || !cfg.Triggers.Matches(trigger) {
		return 0, sql.NullInt64{}, sql.NullInt64{}, false
	}
	if cfg.DurationMinutes > 0 {
		expires = sql.NullInt64{Int64: now.Add(time.Duration(cfg.DurationMinutes) * time.Minute).Unix(), Valid: true}
	}
	if cfg.VolumeBytes > 0 {
		vol = sql.NullInt64{Int64: cfg.VolumeBytes, Valid: true}
	}
	if !expires.Valid && !vol.Valid {
		return 0, sql.NullInt64{}, sql.NullInt64{}, false
	}
	if !cfg.Unlimited {
		if !speedLimit.Valid || cfg.SpeedMbps <= speedLimit.Int64 {
			return 0, sql.NullInt64{}, sql.NullInt64{}, false
		}
		speed = cfg.SpeedMbps
	}
	return speed, expires, vol, true
}

// grantAutoBoostTx issues a tariff-configured boost when trigger matches. An active manual
// boost that ends later (or has no time expiry) is kept untouched.
func grantAutoBoostTx(ctx context.Context, q *db.Queries, u db.User, tariffBoost *TariffBoostConfig, trigger string, now time.Time) error {
	cfg := EffectiveAutoBoost(u, tariffBoost)
	speed, expires, vol, ok := autoBoostSpec(cfg, u.SpeedLimit, trigger, now)
	if !ok {
		return nil
	}
	return q.UpsertTariffAutoBoostBatch(ctx, db.UpsertTariffAutoBoostBatchParams{
		UserIds:     []int64{u.ID},
		SpeedMbps:   []int64{speed},
		Unlimited:   []bool{cfg.Unlimited},
		ExpiresAt:   []int64{expires.Int64},
		VolumeBytes: []int64{vol.Int64},
		ExcludeFup:  []bool{cfg.ExcludeFUP},
		CreatedAt:   now.Unix(),
	})
}

// GrantResetBoosts grants auto-boosts for a batch of users whose traffic period just reset,
// using one query to read policies and one set-based upsert.
func GrantResetBoosts(ctx context.Context, q *db.Queries, ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ListUsersResetBoostConfig(ctx, ids)
	if err != nil || len(rows) == 0 {
		return err
	}
	p := db.UpsertTariffAutoBoostBatchParams{CreatedAt: now.Unix()}
	for _, r := range rows {
		cfg := effectiveAutoBoostRaw(r.UserBoost, DecodeTariffBoost(r.TariffBoost))
		speed, expires, vol, ok := autoBoostSpec(cfg, r.SpeedLimit, BoostTriggerReset, now)
		if !ok {
			continue
		}
		p.UserIds = append(p.UserIds, r.ID)
		p.SpeedMbps = append(p.SpeedMbps, speed)
		p.Unlimited = append(p.Unlimited, cfg.Unlimited)
		p.ExpiresAt = append(p.ExpiresAt, expires.Int64)
		p.VolumeBytes = append(p.VolumeBytes, vol.Int64)
		p.ExcludeFup = append(p.ExcludeFup, cfg.ExcludeFUP)
	}
	if len(p.UserIds) == 0 {
		return nil
	}
	return q.UpsertTariffAutoBoostBatch(ctx, p)
}
