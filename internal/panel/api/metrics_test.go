package api

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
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

// blockingRender is a render that waits for release, counting its calls and noting how its
// context ended.
type blockingRender struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	ctxErr  chan error
}

func newBlockingRender() *blockingRender {
	return &blockingRender{started: make(chan struct{}, 8), release: make(chan struct{}), ctxErr: make(chan error, 8)}
}

func (r *blockingRender) render(ctx context.Context, _ time.Time) ([]byte, error) {
	r.calls.Add(1)
	r.started <- struct{}{}
	select {
	case <-r.release:
		r.ctxErr <- ctx.Err()
		return []byte("text"), nil
	case <-ctx.Done():
		r.ctxErr <- ctx.Err()
		return nil, ctx.Err()
	}
}

// A scraper that goes away while the text is being made leaves on its own and does not cut
// the render short: the scrapers waiting for the same render get its text, and one render
// served them all.
func TestMetricsScrapersShareARenderAndLeaveOnTheirOwn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	var c metricsCache
	r := newBlockingRender()
	first, leave := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := c.text(first, clock, r.render)
		firstDone <- err
	}()
	<-r.started
	type result struct {
		body []byte
		err  error
	}
	others := make(chan result, 3)
	for range 3 {
		go func() {
			body, err := c.text(context.Background(), clock, r.render)
			others <- result{body, err}
		}()
	}
	leave()
	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the scraper that left: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scraper that left waits for the render")
	}
	close(r.release)
	for range 3 {
		if got := <-others; got.err != nil || string(got.body) != "text" {
			t.Fatalf("a scraper that stayed got %q %v", got.body, got.err)
		}
	}
	if err := <-r.ctxErr; err != nil {
		t.Fatalf("the render's context ended with the first scraper: %v", err)
	}
	if n := r.calls.Load(); n != 1 {
		t.Fatalf("%d renders, want one for all", n)
	}
	// Fresh, the text is served without a render.
	if body, err := c.text(context.Background(), clock, r.render); err != nil || string(body) != "text" || r.calls.Load() != 1 {
		t.Fatalf("cached: %q %v, %d renders", body, err, r.calls.Load())
	}
}

// A scraper that found the text stale but reached the shared render only after the render it
// would have waited for had finished takes that render's text: no second render for it.
func TestMetricsScraperLateForARenderTakesItsText(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	var c metricsCache
	r := newBlockingRender()
	close(r.release)
	if body, err := c.text(context.Background(), clock, r.render); err != nil || string(body) != "text" {
		t.Fatalf("the first scrape: %q %v", body, err)
	}
	// Past its own look at the cache, as when the look came before the render above was kept.
	if body, err := c.shared(context.Background(), clock, r.render); err != nil || string(body) != "text" {
		t.Fatalf("the late scrape: %q %v", body, err)
	}
	if n := r.calls.Load(); n != 1 {
		t.Fatalf("%d renders, want one for both", n)
	}
}

// A render that panics fails the scrape, not the panel: it runs on singleflight's goroutine,
// out of net/http's reach, where a panic would end the process. The next scrape renders anew.
func TestMetricsRenderPanicFailsTheScrapeAlone(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	var c metricsCache
	_, err := c.text(context.Background(), clock, func(context.Context, time.Time) ([]byte, error) {
		panic("a bug in the render")
	})
	if err == nil || !strings.Contains(err.Error(), "a bug in the render") {
		t.Fatalf("the scrape of a render that panicked: %v", err)
	}
	body, err := c.text(context.Background(), clock, func(context.Context, time.Time) ([]byte, error) { return []byte("text"), nil })
	if err != nil || string(body) != "text" {
		t.Fatalf("the next scrape: %q %v", body, err)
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
