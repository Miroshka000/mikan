package domain

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

// Seed creates the default inbounds, tariffs and slot pool on a fresh install.
// Each part is created only if its table is empty, so it is safe to call on every start.
// Tariffs are named in the default language set at bootstrap, Russian without one.
func Seed(ctx context.Context, st *store.Store, now time.Time) error {
	inbounds, err := st.Q.ListInbounds(ctx)
	if err != nil {
		return err
	}
	set := settings.New(st.Q)
	initDone, _, err := settings.Get[bool](ctx, set, settings.KeyInitialSeedDone)
	if err != nil {
		return err
	}
	if len(inbounds) > 0 && !initDone {
		if err := settings.Set(ctx, set, settings.KeyInitialSeedDone, true); err != nil {
			return err
		}
	}
	if len(inbounds) == 0 {
		if err := seedOwnNode(ctx, st, set, initDone, now); err != nil {
			return err
		}
	}
	if n, err := st.Q.CountTariffs(ctx); err != nil {
		return err
	} else if n == 0 {
		lang, err := settings.New(st.Q).Lang(ctx)
		if err != nil {
			return err
		}
		name := textutil.Lang(lang).Pick
		defaults := []db.CreateTariffParams{
			{Name: name("Пробный", "Trial"), TrafficLimit: nullInt(5 * GiB), DurationDays: 3, DeviceLimit: nullInt(1), ResetStrategy: "none", Sort: 1},
			{Name: name("Стандарт", "Standard"), TrafficLimit: nullInt(150 * GiB), DurationDays: 30, DeviceLimit: nullInt(3), ResetStrategy: "period", Sort: 2},
			{Name: name("Безлимит", "Unlimited"), DurationDays: 30, DeviceLimit: nullInt(3), ResetStrategy: "none", Sort: 3},
		}
		for _, t := range defaults {
			t.CreatedAt = now.Unix()
			if _, err := st.Q.CreateTariff(ctx, t); err != nil {
				return err
			}
		}
	}
	stats, err := NewPool(st, func() time.Time { return now }).Stats(ctx)
	if err != nil {
		return err
	}
	if stats.Free+stats.Assigned+stats.Burned == 0 {
		return NewPool(st, func() time.Time { return now }).Refill(ctx, RefillBatch)
	}
	return nil
}

// seedOwnNode gives the panel's own node of a fresh install the panel's default mode once,
// and the default inbounds in auto mode. A database without node 1 has nothing to seed; any
// other failure to read it fails the start rather than leaving an auto node without them.
func seedOwnNode(ctx context.Context, st *store.Store, set *settings.Settings, initDone bool, now time.Time) error {
	n1, err := st.Q.GetNode(ctx, 1)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !initDone && n1.Mode == NodeModeAuto {
		mode, err := DefaultNodeMode(ctx, st.Q)
		if err != nil {
			return err
		}
		if mode != n1.Mode {
			if err := st.Q.SetNodeMode(ctx, db.SetNodeModeParams{ID: n1.ID, Mode: mode, UpdatedAt: now.Unix()}); err != nil {
				return err
			}
			n1.Mode = mode
		}
	}
	if !initDone {
		if err := settings.Set(ctx, set, settings.KeyInitialSeedDone, true); err != nil {
			return err
		}
	}
	if n1.Mode != NodeModeAuto {
		return nil
	}
	for _, p := range presets.All {
		if !p.Default {
			continue
		}
		config, err := presets.NewConfig(p.ID, presets.DefaultDest)
		if err != nil {
			return err
		}
		if _, err := createInbound(ctx, st.Q, db.CreateInboundParams{NodeID: 1, Name: p.Name, Preset: p.ID, Port: p.Port, Config: config, CreatedAt: now.Unix(), UpdatedAt: now.Unix()}); err != nil {
			return err
		}
	}
	return nil
}

func nullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
