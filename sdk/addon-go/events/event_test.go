package events

import (
	"encoding/json"
	"testing"
)

// An event of a later panel is read, and what the event does not say is told from an empty value.
func TestEvent(t *testing.T) {
	const wire = `{"id":81234,"type":"user.created","v":2,"at":"2026-12-13T19:40:07Z","subject":{"user":1042,"account":"acc_Q5","later":1},
		"data":{"source":"partner","state":"frozen","traffic_limit":0,"later":[]}}`
	var e Event[UserCreatedData]
	if err := json.Unmarshal([]byte(wire), &e); err != nil {
		t.Fatal(err)
	}
	if e.Type != UserCreated.Name() || e.ID != 81234 || e.Subject.User != 1042 || e.Subject.Account != "acc_Q5" || e.Subject.TgID != 0 || e.At.Year() != 2026 {
		t.Errorf("the envelope is %+v", e)
	}
	d := e.Data
	if d.Source != "partner" || d.State != "frozen" || d.ExpiresAt != nil || d.Name != nil || d.TrafficLimit == nil || *d.TrafficLimit != 0 {
		t.Errorf("the data are %+v", d)
	}
}
