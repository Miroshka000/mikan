package bottext

import (
	"fmt"
	"strconv"
	"time"
)

// State is how a subscription is doing.
type State string

const (
	Active   State = "active"
	Expiring State = "expiring"
	Limited  State = "limited"
	Expired  State = "expired"
	Off      State = "disabled"
)

// Subscription is what the texts say of a subscription, read and counted by the caller.
type Subscription struct {
	Name   string
	Tariff string // its name; "" when there is none or the caller does not tell
	State  State
	// ExpiresAt is the end of the term; zero for one without an end.
	ExpiresAt time.Time
	// The traffic of the period in bytes. Limit is nil for no limit, and Left counts then
	// for nothing; Packages is what is left of the traffic packages, Left has it too.
	Used, Left, Packages int64
	Limit                *int64
	// ResetsAt is when the traffic is counted anew; zero for never.
	ResetsAt time.Time
	// Devices is how many are bound, DeviceLimit how many may be, nil for any number. With
	// OnlineLimit it is how many may be connected at once, however many are bound.
	Devices     int64
	DeviceLimit *int64
	OnlineLimit bool
}

// Vars are the {variables} of the admin's texts that tell of s: the panel's notices and its
// answers to a bot and the bot's own screens have the same ones. {brand} and {link} are
// the caller's to add; {tariff} is there when s tells it.
func (w *WordTable) Vars(s Subscription, now time.Time) map[string]string {
	v := map[string]string{"name": s.Name, "state": w.state(s.State), "until": w.Forever, "days": "—", "term": w.Forever, "reset": ""}
	if s.Tariff != "" {
		v["tariff"] = s.Tariff
	}
	if !s.ExpiresAt.IsZero() {
		left := int((s.ExpiresAt.Sub(now) + 24*time.Hour - time.Second) / (24 * time.Hour))
		v["until"] = w.Date(s.ExpiresAt)
		v["days"] = w.Days(max(0, left))
		v["term"] = fmt.Sprintf(w.TermUntil, v["until"], v["days"])
	}
	v["used"] = w.Bytes(s.Used)
	if s.Limit != nil {
		v["limit"], v["left"] = w.Bytes(*s.Limit), w.Bytes(s.Left)
		v["traffic"] = fmt.Sprintf(w.TrafficOf, v["used"], w.WithPackages(*s.Limit, s.Packages))
	} else {
		v["limit"], v["left"] = w.NoLimit, w.NoLimit
		v["traffic"] = fmt.Sprintf(w.TrafficNoLimit, v["used"])
	}
	if !s.ResetsAt.IsZero() {
		v["reset"] = w.ShortDate(s.ResetsAt)
	}
	v["devices"] = w.devices(s)
	return v
}

func (w *WordTable) state(s State) string {
	switch s {
	case Active:
		return w.StateActive
	case Expiring:
		return w.StateExpiring
	case Limited:
		return w.StateLimited
	case Expired:
		return w.StateExpired
	}
	return w.StateOff
}

func (w *WordTable) devices(s Subscription) string {
	bound := strconv.FormatInt(s.Devices, 10)
	if s.DeviceLimit == nil {
		return bound
	}
	limit := strconv.FormatInt(*s.DeviceLimit, 10)
	if s.OnlineLimit {
		// "3 of 3" would tell of places that this limit does not have: it counts the devices
		// online at once, whichever and however many are bound.
		return fmt.Sprintf(w.OnlineLimit, limit)
	}
	return fmt.Sprintf(w.TrafficOf, bound, limit)
}
