package main

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// eventsContract is the contract with a copy of its events a test may change.
func eventsContract(t *testing.T) *addonspec.Contract {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The table has every event an addon names in a subscription and nothing else: neither the
// template of other addons' events nor the service event gap.
func TestSubscribedEvents(t *testing.T) {
	c := eventsContract(t)
	types, err := subscribedEvents(c)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := types["payment.paid"], (subscribedEvent{scope: "events.payments:read", phase: 1}); got != want {
		t.Errorf("payment.paid is %+v, want %+v", got, want)
	}
	left := 0
	for _, name := range c.Events.Events.Keys {
		if _, ok := types[name]; !ok {
			left++
		}
	}
	if _, gap := types["gap"]; gap || left != 2 {
		t.Errorf("%d events are left out, gap is there: %t; want the template and gap alone", left, gap)
	}
}

// An event opens no earlier than its group, and one whose group or scope is nowhere stops the
// generator.
func TestSubscribedEventsGoByTheirGroup(t *testing.T) {
	const name = "payment.paid"
	later := eventsContract(t)
	g := later.Events.Groups.Items["payments"]
	g.Phase = 3
	later.Events.Groups.Items["payments"] = g
	if types, err := subscribedEvents(later); err != nil || types[name].phase != 3 {
		t.Errorf("a later group: %+v, %v", types[name], err)
	}
	for what, edit := range map[string]func(c *addonspec.Contract){
		"an unknown group": func(c *addonspec.Contract) { delete(c.Events.Groups.Items, "payments") },
		"an unknown scope": func(c *addonspec.Contract) { delete(c.Scopes.Scopes.Items, "events.payments:read") },
		"no events":        func(c *addonspec.Contract) { c.Events.Events.Keys = nil },
	} {
		c := eventsContract(t)
		edit(c)
		if types, err := subscribedEvents(c); err == nil {
			t.Errorf("%s: %d events", what, len(types))
		}
	}
}
