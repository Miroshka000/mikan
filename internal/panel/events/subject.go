package events

// SubjectState is what the subscriber of an event looked like right after the change it tells
// of, kept beside the event (addon_events.subject_state) for addons v3: a permission of a
// segment is checked against it (v3store.Feed), and the events of a subscription carry a part
// of it (fieldset user_state of spec/addons/events.yaml). An event of no subscriber (node.*)
// has none, and neither has one written before the panel kept it. It never leaves the panel
// whole: Event, which the addons of protocol 2 and the webhooks get, does not hold it.
type SubjectState struct {
	// TgID is the account the subscription of an event that names no account itself (device.*)
	// is linked to; 0: none, or the event names it (Event.TgID).
	TgID int64 `json:"tg_id,omitempty"`
	// Subscriptions are the subscription the event names, or every subscription of the account
	// when it names an account alone; empty when there is none any more.
	Subscriptions []SubscriptionState `json:"subscriptions"`
}

// SubscriptionState is a subscription in a SubjectState; what it is not in or does not have is
// left out.
type SubscriptionState struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	State  string   `json:"state"` // model.State
	Tariff int64    `json:"tariff,omitempty"`
	Group  int64    `json:"group,omitempty"` // its own, or else its tariff's
	Folder int64    `json:"folder,omitempty"`
	Tags   []string `json:"tags"`
	// Annotations are what addons put on it, <iid>:x.<ns>.<key>=<value>, by the names a segment of the
	// grant of the same installation asked for then.
	Annotations []string `json:"annotations,omitempty"`
	// ExpiresAt is when its term ends, unix seconds; 0: never.
	ExpiresAt int64 `json:"expires_at,omitempty"`
	// TrafficLimit is its limit in bytes; nil: no limit.
	TrafficLimit *int64 `json:"traffic_limit,omitempty"`
}

// Subscription is the state of the subscription id, when s holds it.
func (s *SubjectState) Subscription(id int64) (SubscriptionState, bool) {
	if s == nil {
		return SubscriptionState{}, false
	}
	for _, sub := range s.Subscriptions {
		if sub.ID == id {
			return sub, true
		}
	}
	return SubscriptionState{}, false
}
