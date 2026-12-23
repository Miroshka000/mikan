package account

import (
	"context"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Load reads the subscriptions ids as the texts of a bot tell of them, by id, in two queries however
// many they are; one that is gone is left out. The state is the panel's (model.State): "disabled" is
// what the contract of the notices calls "off".
func Load(ctx context.Context, q *db.Queries, ids []int64, now time.Time) (map[int64]bottext.Subscription, error) {
	rows, err := q.ListAccountSubscriptions(ctx, ids)
	if err != nil {
		return nil, err
	}
	grants, err := domain.GrantsLeftOf(ctx, q, ids, now)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bottext.Subscription, len(rows))
	for _, r := range rows {
		s := subscriptionOf(model.User(r.User), grants.Main(r.User.ID), now)
		s.Tariff, s.Devices = r.Tariff, r.Devices
		out[r.User.ID] = s
	}
	return out, nil
}

// subscriptionOf is u with packages of the main traffic left, without what its row does not hold: the
// name of the tariff and the bound devices.
func subscriptionOf(u model.User, packages int64, now time.Time) bottext.Subscription {
	used := u.UsedUp + u.UsedDown
	s := bottext.Subscription{Name: u.Name, State: bottext.State(model.State(u, packages, now)), Used: used,
		Left: model.TrafficLeft(u.TrafficLimit, used, packages), Packages: packages, OnlineLimit: !model.BindsDevices(u.DeviceMode)}
	if u.ExpiresAt.Valid {
		s.ExpiresAt = model.Time(u.ExpiresAt.Int64)
	}
	if u.TrafficLimit.Valid {
		s.Limit = &u.TrafficLimit.Int64
	}
	if u.DeviceLimit.Valid {
		s.DeviceLimit = &u.DeviceLimit.Int64
	}
	if t, ok := model.NextReset(u, now); ok {
		s.ResetsAt = t
	}
	return s
}
