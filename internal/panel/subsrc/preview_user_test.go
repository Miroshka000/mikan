package subsrc

import (
	"fmt"
	"net/http"
	"testing"
)

// The admin's preview is made of the user as it is when the preview reads the count of its
// own changes, as a fetch is: a user whose card was narrowed to one protocol after the caller
// read it is previewed with that protocol alone, under the version of that change, never with
// every server of the user it was.
func TestPreviewIsOfTheUserItCounts(t *testing.T) {
	e := reachSetup(t)
	stale := e.user
	hy := e.inbound("hysteria2")
	if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE users SET inbounds = $1 WHERE id = $2", fmt.Sprintf("[%d]", hy.ID), stale.ID); err != nil {
		t.Fatal(err)
	}
	p, err := e.h.PreviewUser(e.ctx, stale, PreviewInput{Headers: http.Header{"User-Agent": {reachUA}}})
	if err != nil {
		t.Fatal(err)
	}
	served := 0
	for _, px := range p.Served {
		if px.Inbound == 0 {
			continue
		}
		served++
		if px.Inbound != hy.ID {
			t.Errorf("the preview of a user narrowed to %s serves %s: made of the user the caller read", hy.Name, px.Name)
		}
	}
	if served == 0 {
		t.Fatalf("no servers: %s %s", p.Outcome, p.Stub)
	}
}
