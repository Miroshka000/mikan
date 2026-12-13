package nodesync

import (
	"context"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

func (m *Manager) activeFUPConfigs() (map[int64]domain.FUPConfig, bool) {
	return m.speed.ActiveConfigs()
}

func effectiveFUPMap(users []db.User, tariffFUP map[int64]*domain.FUPConfig) map[int64]domain.FUPConfig {
	var out map[int64]domain.FUPConfig
	for _, u := range users {
		var tf *domain.FUPConfig
		if u.TariffID.Valid {
			tf = tariffFUP[u.TariffID.Int64]
		}
		eff := domain.EffectiveFUP(u, tf)
		if eff == nil || len(eff.Tiers) == 0 {
			continue
		}
		if out == nil {
			out = make(map[int64]domain.FUPConfig)
		}
		out[u.ID] = eff.Normalized()
	}
	return out
}

func fupUserSet(cfgs map[int64]domain.FUPConfig) map[int64]bool {
	if len(cfgs) == 0 {
		return nil
	}
	set := make(map[int64]bool, len(cfgs))
	for uid := range cfgs {
		set[uid] = true
	}
	return set
}

// recordSpeedOutcome updates FUP rolling windows after a traffic batch has committed
// against the tracker's published active FUP map (zero DB reads per batch) and notifies
// all nodes on any speed change.
func (m *Manager) recordSpeedOutcome(outcome domain.TrafficOutcome, now time.Time) {
	if len(outcome.UserTraffic) == 0 && !outcome.BoostChanged {
		return
	}
	changed := outcome.BoostChanged
	if cfgs, ready := m.activeFUPConfigs(); ready && len(cfgs) > 0 {
		for uid, d := range outcome.UserTraffic {
			if outcome.ExcludeFUP[uid] {
				continue
			}
			if _, ok := cfgs[uid]; !ok {
				continue
			}
			if m.speed.RecordAndEvaluate(uid, d.Main, d.Pool, now) {
				changed = true
			}
		}
	}
	if changed {
		m.PoliciesChanged()
	}
}

// maintainSpeed deletes expired boosts and re-evaluates tracked users atomically under
// SpeedTracker's lock.
func (m *Manager) maintainSpeed(ctx context.Context, now time.Time) {
	expired, err := m.st.Q.DeleteExpiredUserBoosts(ctx, now.Unix())
	if err != nil {
		m.log.Error("expire user boosts", "err", err)
	}
	fupChanged := m.speed.ReevaluateAll(now)
	if expired > 0 || fupChanged {
		m.PoliciesChanged()
	}
}
