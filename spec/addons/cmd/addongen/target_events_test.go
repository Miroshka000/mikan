package main

import (
	"maps"
	"slices"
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

// What the panel projects an event by: whom its envelope names, and the class of each field of
// its data, those of the field set it includes among them.
func TestEventForm(t *testing.T) {
	c := eventsContract(t)
	form, err := eventForm(c, "user.granted")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"user", "account"}; !slices.Equal(form.subject, want) {
		t.Errorf("the subject is %q, want %q", form.subject, want)
	}
	want := map[string]string{"days": "public", "bytes": "public", "pool": "public", "addon": "public", "state": "public",
		"tariff": "public", "expires_at": "public", "traffic_limit": "public", "name": "pii"}
	if !maps.Equal(form.data, want) {
		t.Errorf("the data is %v, want %v", form.data, want)
	}
	if form, err := eventForm(c, "node.down"); err != nil || len(form.subject) != 0 {
		t.Errorf("the subject of a node's event: %q, %v", form.subject, err)
	}
}

// A field no addon may see, one that says nothing of its class, a field set that is nowhere and
// a subject the envelope lacks stop the generator: the panel would drop them without a word.
func TestEventFormRefusesWhatItCannotClass(t *testing.T) {
	const name = "user.created"
	for what, edit := range map[string]func(c *addonspec.Contract, e *addonspec.Event){
		"a secret": func(_ *addonspec.Contract, e *addonspec.Event) {
			e.Data.Fields.Items = map[string]addonspec.EventField{"source": {Type: "string", Class: "secret"}}
		},
		"no class": func(_ *addonspec.Contract, e *addonspec.Event) {
			e.Data.Fields.Items = map[string]addonspec.EventField{"source": {Type: "string"}}
		},
		"an unknown field set": func(c *addonspec.Contract, _ *addonspec.Event) { delete(c.Events.Fieldsets.Items, "user_state") },
		"a field of the set given twice": func(_ *addonspec.Contract, e *addonspec.Event) {
			e.Data.Fields = addonspec.Ordered[addonspec.EventField]{Keys: []string{"state"}, Items: map[string]addonspec.EventField{"state": {Class: "public"}}}
		},
		"an unknown subject": func(_ *addonspec.Contract, e *addonspec.Event) { e.Subject = []string{"device"} },
	} {
		c := eventsContract(t)
		e := c.Events.Events.Items[name]
		edit(c, &e)
		c.Events.Events.Items[name] = e
		if form, err := eventForm(c, name); err == nil {
			t.Errorf("%s: %+v", what, form)
		}
	}
}
