package autotune

import (
	"testing"

	"mikan/internal/panel/store/db"
)

// A blocked port moves on the round's view of the inbound. The admin, or a move off a port
// another program holds, may have moved it since the round read it: their port stands.
func TestMovingABlockedPortKeepsAPortSetMeanwhile(t *testing.T) {
	e := setup(t)
	w, err := e.tn.load(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	x := e.inbound(t, "vless-xhttp")
	if _, err := e.st.Q.UpdateInbound(e.ctx, db.UpdateInboundParams{Port: "2443", Enabled: x.Enabled, Config: x.Config, DisplayName: x.DisplayName,
		UpdatedAt: x.UpdatedAt + 1, ID: x.ID}); err != nil {
		t.Fatal(err)
	}

	told := e.ch.slots
	e.tn.movePort(e.ctx, w, w.nodes[0], x, "blocked", Why{})
	if got := e.inbound(t, "vless-xhttp").Port; got != "2443" {
		t.Fatalf("the port set meanwhile was overwritten with %s", got)
	}
	if ev := e.events(t); len(ev) != 0 {
		t.Fatalf("no move happened, yet events: %+v", ev)
	}
	if e.ch.slots != told {
		t.Fatal("the nodes were told of a move that did not happen")
	}
}
