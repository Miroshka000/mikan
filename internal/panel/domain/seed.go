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
	if err := seedOwnNode(ctx, st, set, len(inbounds) == 0, initDone, now); err != nil {
		return err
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

// seedOwnNode seeds the panel's own node: once on a fresh install (fresh: no inbounds at all
// yet), and when a panel installed without one gets it later (seedLateOwnNode). A database
// without node 1 is a panel installed alone, which is noted for the node it may get. Any
// other failure to read it fails the start rather than leaving an auto node without them.
func seedOwnNode(ctx context.Context, st *store.Store, set *settings.Settings, fresh, initDone bool, now time.Time) error {
	absent, _, err := settings.Get[bool](ctx, set, settings.KeyLocalNodeAbsent)
	if err != nil {
		return err
	}
	n1, err := st.Q.GetNode(ctx, store.LocalNode)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if absent {
			return nil
		}
		return settings.Set(ctx, set, settings.KeyLocalNodeAbsent, true)
	case err != nil:
		return err
	case absent:
		return seedLateOwnNode(ctx, st, n1, now)
	case fresh:
		return seedFreshOwnNode(ctx, st, set, n1, initDone, now)
	}
	return nil
}

// seedLateOwnNode makes the own node a panel installed alone got later what a node the admin
// adds is (AddNode): the panel's default mode, and in auto mode the default inbounds, unless
// it has some of its own already. The other nodes and their inbounds stay as they are.
func seedLateOwnNode(ctx context.Context, st *store.Store, n1 db.Node, now time.Time) error {
	return st.Tx(ctx, func(q *db.Queries) error {
		mode := n1.Mode
		if mode == NodeModeAuto {
			var err error
			if mode, err = DefaultNodeMode(ctx, q); err != nil {
				return err
			}
		}
		if mode != n1.Mode {
			if err := q.SetNodeMode(ctx, db.SetNodeModeParams{ID: n1.ID, Mode: mode, UpdatedAt: now.Unix()}); err != nil {
				return err
			}
		}
		own, err := q.ListNodeInbounds(ctx, n1.ID)
		if err != nil {
			return err
		}
		if mode == NodeModeAuto && len(own) == 0 {
			if err := createDefaultInbounds(ctx, q, n1.ID, now); err != nil {
				return err
			}
		}
		txSet := settings.New(q)
		if err := settings.Set(ctx, txSet, settings.KeyInitialSeedDone, true); err != nil {
			return err
		}
		return settings.Set(ctx, txSet, settings.KeyLocalNodeAbsent, false)
	})
}

// seedFreshOwnNode gives the own node of a fresh install the panel's default mode once, and
// the default inbounds in auto mode.
func seedFreshOwnNode(ctx context.Context, st *store.Store, set *settings.Settings, n1 db.Node, initDone bool, now time.Time) error {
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
	return createDefaultInbounds(ctx, st.Q, n1.ID, now)
}

// createDefaultInbounds gives node id the inbounds of the default presets on their own ports,
// as a node in auto mode starts with them.
func createDefaultInbounds(ctx context.Context, q *db.Queries, id int64, now time.Time) error {
	for _, p := range presets.All {
		if !p.Default {
			continue
		}
		config, err := presets.NewConfig(p.ID, presets.DefaultDest)
		if err != nil {
			return err
		}
		if _, err := createInbound(ctx, q, db.CreateInboundParams{NodeID: id, Name: p.Name, Preset: p.ID, Port: p.Port, Config: config, CreatedAt: now.Unix(), UpdatedAt: now.Unix()}); err != nil {
			return err
		}
	}
	return nil
}

func nullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
