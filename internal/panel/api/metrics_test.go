package api

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/storetest"
)

// The store's retried transactions are a counter of the scrape, not a number for tests.
func TestMetricsCountSerializationRetries(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Unix(1_800_000_000, 0)
	h := &handlers{d: Deps{Store: st, Now: func() time.Time { return now }, Version: "test"}}
	body, err := h.renderMetrics(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	want := "# TYPE mikan_db_serialization_retries_total counter\nmikan_db_serialization_retries_total 0\n"
	if !strings.Contains(string(body), want) {
		t.Fatalf("no retries counter in:\n%s", body)
	}
}

// listeningNodes answers every node's health as up, with the same listeners on each.
type listeningNodes struct {
	NodeRuntime
	listeners []nodeapi.ListenerStatus
}

func (n listeningNodes) Health(int64) (nodesync.HealthView, bool) {
	return nodesync.HealthView{OK: true, Listeners: n.listeners}, true
}

var inboundUpLine = regexp.MustCompile(`(?m)^mikan_inbound_up\{node_id="(\d+)",.*,inbound_id="(\d*)",`)

// Inbound names are unique on a node, not across nodes: two nodes' inbounds of one name are
// each their own node's inbound in the scrape, by id.
func TestMetricsInboundIDIsItsNodes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, own, other := deviceReportsEnv(t, now)
	h.d.Version = "test"
	h.d.Nodes = listeningNodes{listeners: []nodeapi.ListenerStatus{{Name: own[0].Name, OK: true}}}
	body, err := h.renderMetrics(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range inboundUpLine.FindAllStringSubmatch(string(body), -1) {
		got[m[1]] = m[2]
	}
	want := map[string]string{
		strconv.FormatInt(own[0].NodeID, 10): strconv.FormatInt(own[0].ID, 10),
		strconv.FormatInt(other.NodeID, 10):  strconv.FormatInt(other.ID, 10),
	}
	for node, id := range want {
		if got[node] != id {
			t.Errorf("node %s: inbound_id %q, want %q\n%s", node, got[node], id, body)
		}
	}
}
