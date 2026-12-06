package filters

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/safefetch"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

type listPage struct {
	status int
	body   string
}

// listsKit is the lists' service on a store of its own, with a list server on httptest's
// 127.0.0.1 that its fetcher treats as a public address.
type listsKit struct {
	t       *testing.T
	st      *store.Store
	lists   *Lists
	srv     *httptest.Server
	now     time.Time
	changed atomic.Int32

	mu    sync.Mutex
	pages map[string]listPage
	hits  map[string]int
	// gate, when set, holds every request until it closes; active and most count the
	// requests held at once.
	gate         chan struct{}
	active, most atomic.Int32
}

func newListsKit(t *testing.T) *listsKit {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k := &listsKit{t: t, st: st, now: time.Unix(1_800_000_000, 0), pages: map[string]listPage{}, hits: map[string]int{}}
	k.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if k.gate != nil {
			n := k.active.Add(1)
			for most := k.most.Load(); n > most && !k.most.CompareAndSwap(most, n); most = k.most.Load() {
			}
			<-k.gate
			k.active.Add(-1)
		}
		k.mu.Lock()
		p, ok := k.pages[r.URL.Path]
		k.hits[r.URL.Path]++
		k.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(p.status)
		_, _ = w.Write([]byte(p.body))
	}))
	t.Cleanup(k.srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(k.srv.Certificate())
	server := netip.MustParseAddr("127.0.0.1")
	k.lists = newLists(ListsDeps{Store: st, Changed: func() { k.changed.Add(1) }, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return k.now }},
		safefetch.Options{Allowed: func(a netip.Addr) bool { return a == server || safefetch.PublicAddr(a) }, TLS: &tls.Config{RootCAs: roots}, Timeout: 5 * time.Second, Agent: "mikan-panel/test"})
	return k
}

func (k *listsKit) serve(path string, status int, body string) {
	k.mu.Lock()
	k.pages[path] = listPage{status, body}
	k.mu.Unlock()
}

func (k *listsKit) hitsOf(path string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.hits[path]
}

func (k *listsKit) networks(id int64) string {
	k.t.Helper()
	text, err := k.st.Q.GetIngressListNetworks(context.Background(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return "<none>"
	}
	if err != nil {
		k.t.Fatal(err)
	}
	return text
}

// apartList is n addresses of first.0.0.0/8, none next to another: n networks once merged.
func apartList(first byte, n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(netip.AddrFrom4([4]byte{first, byte(i >> 15), byte(i >> 7), byte(i << 1)}).String() + "\n")
	}
	return b.String()
}

// A download that fails leaves the last good one in force: the nodes keep refusing its
// networks, and the list says why and when the last attempt failed. A broken or poisoned
// download (an error page, a list of 0.0.0.0/1) is such a failure too.
func TestIngressListKeepsTheLastGoodDownload(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	k.serve("/scan.txt", http.StatusOK, "# scanners\n203.0.113.0/24\n198.51.100.7\n0.0.0.0/1\n")
	row, err := k.lists.Create(ctx, ListInput{Name: " Scanners ", URL: k.srv.URL + "/scan.txt", Enabled: true})
	if err != nil || row.Name != "Scanners" || row.Sha256 != "" {
		t.Fatalf("create: %+v, %v", row, err)
	}
	good, err := k.lists.Refresh(ctx, row.ID)
	if err != nil || good.NetworkCount != 2 || good.Skipped != 1 || good.Sha256 == "" || good.LastError != "" || good.ResponseCode != http.StatusOK ||
		good.FetchedAt != k.now.Unix() || good.CheckedAt != k.now.Unix() || k.networks(row.ID) != "198.51.100.7/32\n203.0.113.0/24" || k.changed.Load() != 1 {
		t.Fatalf("a good download: %+v, %v, %q, told %d", good, err, k.networks(row.ID), k.changed.Load())
	}
	for _, c := range []struct {
		status int
		body   string
		code   string
	}{
		{http.StatusInternalServerError, "oops", FailStatus},
		{http.StatusOK, "<html><body>Sign in</body></html>", FailFormat},
		{http.StatusOK, "0.0.0.0/1\n128.0.0.0/1\n", FailFormat},
	} {
		k.now = k.now.Add(time.Hour)
		k.serve("/scan.txt", c.status, c.body)
		got, err := k.lists.Refresh(ctx, row.ID)
		if err != nil || got.LastError != c.code || got.ResponseCode != int32(c.status) || got.CheckedAt != k.now.Unix() ||
			got.Sha256 != good.Sha256 || got.NetworkCount != 2 || got.FetchedAt != good.FetchedAt || k.networks(row.ID) != "198.51.100.7/32\n203.0.113.0/24" {
			t.Fatalf("%s: %+v, %v", c.code, got, err)
		}
	}
	if k.changed.Load() != 1 {
		t.Fatalf("a failed download told the nodes: %d", k.changed.Load())
	}
	// The same networks again: the error goes, the nodes have nothing new to hear.
	k.serve("/scan.txt", http.StatusOK, "198.51.100.7\n203.0.113.0/24\n")
	if got, err := k.lists.Refresh(ctx, row.ID); err != nil || got.LastError != "" || got.Sha256 != good.Sha256 || k.changed.Load() != 1 {
		t.Fatalf("the same download: %+v, %v, told %d", got, err, k.changed.Load())
	}
	k.serve("/scan.txt", http.StatusOK, "198.51.100.0/24\n")
	if got, err := k.lists.Refresh(ctx, row.ID); err != nil || got.Sha256 == good.Sha256 || k.networks(row.ID) != "198.51.100.0/24" || k.changed.Load() != 2 {
		t.Fatalf("a new download: %+v, %v, told %d", got, err, k.changed.Load())
	}
	if _, err := k.lists.Refresh(ctx, row.ID+100); !errors.Is(err, ErrListNotFound) {
		t.Fatalf("no such list: %v", err)
	}
}

// What the admin may add: a name, an https address of a public host, each address once, at
// most MaxLists lists.
func TestIngressListInput(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	for _, c := range []struct {
		in   ListInput
		want error
	}{
		{ListInput{Name: "  ", URL: "https://lists.example/a"}, ErrListName},
		{ListInput{Name: strings.Repeat("я", MaxListName+1), URL: "https://lists.example/a"}, ErrListName},
		{ListInput{Name: "plain", URL: "http://lists.example/a"}, ErrListURLScheme},
		{ListInput{Name: "local", URL: "https://10.0.0.1/a"}, ErrListURLLocal},
		{ListInput{Name: "creds", URL: "https://user:pw@lists.example/a"}, ErrListURL},
	} {
		if _, err := k.lists.Create(ctx, c.in); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v, want %v", c.in, err, c.want)
		}
	}
	first, err := k.lists.Create(ctx, ListInput{Name: "first", URL: "https://lists.example/0"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.lists.Create(ctx, ListInput{Name: "again", URL: "https://lists.example/0"}); !errors.Is(err, ErrListURLTaken) {
		t.Fatalf("an address twice: %v", err)
	}
	for i := 1; i < MaxLists; i++ {
		if _, err := k.lists.Create(ctx, ListInput{Name: "l" + strconv.Itoa(i), URL: "https://lists.example/" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := k.lists.Create(ctx, ListInput{Name: "one too many", URL: "https://lists.example/x"}); !errors.Is(err, ErrListLimit) {
		t.Fatalf("past the limit: %v", err)
	}
	name := "renamed"
	if got, err := k.lists.Update(ctx, first.ID, ListPatch{Name: &name}); err != nil || got.Name != name || got.Url != first.Url {
		t.Fatalf("rename: %+v, %v", got, err)
	}
	taken := "https://lists.example/1"
	if _, err := k.lists.Update(ctx, first.ID, ListPatch{URL: &taken}); !errors.Is(err, ErrListURLTaken) {
		t.Fatalf("another list's address: %v", err)
	}
	if _, err := k.lists.Update(ctx, 1<<40, ListPatch{Name: &name}); !errors.Is(err, ErrListNotFound) {
		t.Fatalf("no such list: %v", err)
	}
	if err := k.lists.Delete(ctx, 1<<40); !errors.Is(err, ErrListNotFound) {
		t.Fatalf("delete no such list: %v", err)
	}
}

// The enabled lists add at most MaxListsNetworks networks together: a download that would pass
// that is not taken, and a list that would is not turned on.
func TestIngressListsTotal(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	k.serve("/a", http.StatusOK, apartList(1, MaxListNetworks))
	k.serve("/b", http.StatusOK, apartList(2, MaxListNetworks))
	k.serve("/c", http.StatusOK, apartList(3, MaxListsNetworks-2*MaxListNetworks+1))
	var ids []int64
	for _, path := range []string{"/a", "/b", "/c"} {
		row, err := k.lists.Create(ctx, ListInput{Name: path, URL: k.srv.URL + path, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	for _, id := range ids[:2] {
		if got, err := k.lists.Refresh(ctx, id); err != nil || got.NetworkCount != MaxListNetworks {
			t.Fatalf("list %d: %+v, %v", id, got.NetworkCount, err)
		}
	}
	if got, err := k.lists.Refresh(ctx, ids[2]); err != nil || got.LastError != FailTotal || got.NetworkCount != 0 || k.networks(ids[2]) != "<none>" {
		t.Fatalf("past the total: %+v, %v", got, err)
	}
	off, on := false, true
	if _, err := k.lists.Update(ctx, ids[1], ListPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if got, err := k.lists.Refresh(ctx, ids[2]); err != nil || got.LastError != "" || got.NetworkCount != int32(MaxListsNetworks-2*MaxListNetworks+1) {
		t.Fatalf("with a list off: %+v, %v", got, err)
	}
	if _, err := k.lists.Update(ctx, ids[1], ListPatch{Enabled: &on}); !errors.Is(err, ErrListTotal) {
		t.Fatalf("turned on past the total: %v", err)
	}
	// A list that is off is downloaded on the admin's word all the same.
	if got, err := k.lists.Refresh(ctx, ids[1]); err != nil || got.LastError != "" || got.Enabled {
		t.Fatalf("a list that is off: %+v, %v", got, err)
	}
}

// slash8s is the /8 networks first.0.0.0/8 to (first+n-1).0.0.0/8, one per line.
func slash8s(first, n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(strconv.Itoa(first+i) + ".0.0.0/8\n")
	}
	return b.String()
}

// The enabled lists together refuse at most an eighth of the internet, merged: two lists at
// their own limit of a sixteenth fit, one /8 more is refused, a list of networks the others
// hold already adds nothing, and a list downloaded while it was off is weighed when it is
// turned on, or turning it off and on would get past the total.
func TestIngressListsTotalSpan(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	k.serve("/a", http.StatusOK, slash8s(20, 16))
	k.serve("/b", http.StatusOK, slash8s(40, 16))
	k.serve("/inside", http.StatusOK, slash8s(24, 8))
	k.serve("/c", http.StatusOK, slash8s(60, 1))
	create := func(path string) int64 {
		t.Helper()
		row, err := k.lists.Create(ctx, ListInput{Name: path, URL: k.srv.URL + path, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	refresh := func(id int64, wantErr string) db.IngressList {
		t.Helper()
		got, err := k.lists.Refresh(ctx, id)
		if err != nil || got.LastError != wantErr {
			t.Fatalf("list %d: error %q, %v; want %q", id, got.LastError, err, wantErr)
		}
		return got
	}
	a, b := create("/a"), create("/b")
	refresh(a, "")
	refresh(b, "")
	refresh(create("/inside"), "")
	c := create("/c")
	if got := refresh(c, FailTotalWide); got.NetworkCount != 0 || k.networks(c) != "<none>" {
		t.Fatalf("past the eighth: %+v, %s", got, k.networks(c))
	}
	off, on := false, true
	if _, err := k.lists.Update(ctx, c, ListPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if got := refresh(c, ""); got.NetworkCount != 1 {
		t.Fatalf("a list that is off is downloaded: %+v", got)
	}
	if _, err := k.lists.Update(ctx, c, ListPatch{Enabled: &on}); !errors.Is(err, ErrListWide) {
		t.Fatalf("turned on past the eighth: %v", err)
	}
	if _, err := k.lists.Update(ctx, b, ListPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if row, err := k.lists.Update(ctx, c, ListPatch{Enabled: &on}); err != nil || !row.Enabled {
		t.Fatalf("turned on with another list off: %+v, %v", row, err)
	}
}

// A list given another address starts again, and the nodes hear of whatever of a list they
// refuse going: its download, its switch, the list itself.
func TestIngressListChanges(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	k.serve("/a", http.StatusOK, "203.0.113.0/24\n")
	row, err := k.lists.Create(ctx, ListInput{Name: "a", URL: k.srv.URL + "/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.lists.Refresh(ctx, row.ID); err != nil || k.changed.Load() != 1 {
		t.Fatalf("download: %v, told %d", err, k.changed.Load())
	}
	moved := k.srv.URL + "/b"
	got, err := k.lists.Update(ctx, row.ID, ListPatch{URL: &moved})
	if err != nil || got.Sha256 != "" || got.NetworkCount != 0 || got.FetchedAt != 0 || got.CheckedAt != 0 || k.networks(row.ID) != "<none>" || k.changed.Load() != 2 {
		t.Fatalf("a new address: %+v, %v, %q, told %d", got, err, k.networks(row.ID), k.changed.Load())
	}
	k.serve("/b", http.StatusOK, "198.51.100.0/24\n")
	if _, err := k.lists.Refresh(ctx, row.ID); err != nil || k.changed.Load() != 3 {
		t.Fatalf("download: %v, told %d", err, k.changed.Load())
	}
	name := "b"
	if _, err := k.lists.Update(ctx, row.ID, ListPatch{Name: &name}); err != nil || k.changed.Load() != 3 {
		t.Fatalf("a new name is nothing to the nodes: %v, told %d", err, k.changed.Load())
	}
	off := false
	if _, err := k.lists.Update(ctx, row.ID, ListPatch{Enabled: &off}); err != nil || k.changed.Load() != 4 {
		t.Fatalf("off: %v, told %d", err, k.changed.Load())
	}
	if err := k.lists.Delete(ctx, row.ID); err != nil || k.changed.Load() != 4 {
		t.Fatalf("a list that was off goes: %v, told %d", err, k.changed.Load())
	}
	if k.networks(row.ID) != "<none>" {
		t.Fatal("the networks of a list that went stay")
	}
}

// The worker downloads the enabled lists that are due: never tried, tried RefreshEvery ago, or
// retryEvery after a failure; a list just added at once.
func TestIngressListsWorker(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	k.serve("/a", http.StatusOK, "203.0.113.0/24\n")
	a, err := k.lists.Create(ctx, ListInput{Name: "a", URL: k.srv.URL + "/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.lists.Create(ctx, ListInput{Name: "b", URL: k.srv.URL + "/b"}); err != nil {
		t.Fatal(err)
	}
	k.lists.refreshDue(ctx)
	k.lists.refreshDue(ctx)
	if k.hitsOf("/a") != 1 || k.hitsOf("/b") != 0 {
		t.Fatalf("due once, off never: %d %d", k.hitsOf("/a"), k.hitsOf("/b"))
	}
	k.now = k.now.Add(RefreshEvery - time.Second)
	k.lists.refreshDue(ctx)
	k.now = k.now.Add(time.Second)
	k.lists.refreshDue(ctx)
	if k.hitsOf("/a") != 2 {
		t.Fatalf("due again after RefreshEvery: %d", k.hitsOf("/a"))
	}
	k.serve("/a", http.StatusBadGateway, "")
	k.now = k.now.Add(RefreshEvery)
	k.lists.refreshDue(ctx)
	k.now = k.now.Add(retryEvery)
	k.lists.refreshDue(ctx)
	if got, _ := k.lists.Refresh(ctx, a.ID); k.hitsOf("/a") != 5 || got.LastError != FailStatus {
		t.Fatalf("a failure is tried again sooner: %d, %+v", k.hitsOf("/a"), got)
	}

	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		k.lists.Run(run)
		close(done)
	}()
	k.serve("/c", http.StatusOK, "198.51.100.0/24\n")
	if _, err := k.lists.Create(ctx, ListInput{Name: "c", URL: k.srv.URL + "/c", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); k.hitsOf("/c") == 0; {
		if time.Now().After(deadline) {
			t.Fatal("a list just added is not downloaded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
}

// The admin's "Refresh now" and the worker download fetchParallel lists at once, together: each
// download may hold some twenty megabytes while it is read.
func TestIngressListsDownloadFewAtOnce(t *testing.T) {
	k := newListsKit(t)
	k.gate = make(chan struct{})
	ctx := context.Background()
	const lists = 5
	ids := make([]int64, lists)
	for i := range lists {
		path := "/few" + strconv.Itoa(i)
		k.serve(path, http.StatusOK, "203.0.113."+strconv.Itoa(i)+"\n")
		row, err := k.lists.Create(ctx, ListInput{Name: "few " + strconv.Itoa(i), URL: k.srv.URL + path, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = row.ID
	}
	var wg sync.WaitGroup
	errs := make([]error, lists)
	for i, id := range ids {
		wg.Go(func() { _, errs[i] = k.lists.Refresh(ctx, id) })
	}
	deadline := time.Now().Add(10 * time.Second)
	for k.active.Load() < fetchParallel && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// The others would have reached the server by now if nothing held them back.
	time.Sleep(200 * time.Millisecond)
	close(k.gate)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("list %d: %v", i, err)
		}
	}
	if most := k.most.Load(); most != fetchParallel {
		t.Fatalf("%d downloads at once, want %d", most, fetchParallel)
	}

	// The worker's pass over the lists that are due takes the same slots.
	k.gate = make(chan struct{})
	k.most.Store(0)
	for i := range lists {
		path := "/due" + strconv.Itoa(i)
		k.serve(path, http.StatusOK, "198.51.100."+strconv.Itoa(i)+"\n")
		if _, err := k.lists.Create(ctx, ListInput{Name: "due " + strconv.Itoa(i), URL: k.srv.URL + path, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	pass := make(chan struct{})
	go func() {
		k.lists.refreshDue(ctx)
		close(pass)
	}()
	deadline = time.Now().Add(10 * time.Second)
	for k.active.Load() < fetchParallel && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	close(k.gate)
	<-pass
	if most := k.most.Load(); most != fetchParallel {
		t.Fatalf("the worker: %d downloads at once, want %d", most, fetchParallel)
	}
	for i := range lists {
		if hits := k.hitsOf("/due" + strconv.Itoa(i)); hits != 1 {
			t.Fatalf("the worker downloaded list %d %d times", i, hits)
		}
	}
}

// A node added or given another address wakes the worker, which looks its name up at once: the
// lists spare it then, not at the next tick. Wakes that pile up are one.
func TestIngressListsWakeForNodes(t *testing.T) {
	l := newLists(ListsDeps{Log: slog.New(slog.DiscardHandler), Now: time.Now}, safefetch.Options{})
	l.NodesChanged()
	l.NodesChanged()
	select {
	case <-l.wake:
	default:
		t.Fatal("a changed node does not wake the worker")
	}
	select {
	case <-l.wake:
		t.Fatal("two wakes are two passes")
	default:
	}
}

// A download under way is waited for by a second one of the same list from the same address;
// one from a new address does not wait for the old one.
func TestIngressListDownloadsOnceAtATime(t *testing.T) {
	l := newLists(ListsDeps{Log: slog.New(slog.DiscardHandler), Now: time.Now}, safefetch.Options{})
	old := download{id: 1, url: "https://lists.example/a"}
	done, first := l.begin(old)
	if again, second := l.begin(old); !first || second || again != done {
		t.Fatal("a second download of the same list did not wait for the first")
	}
	if _, first := l.begin(download{id: 1, url: "https://lists.example/b"}); !first {
		t.Fatal("a download from a new address waited for the old one")
	}
	l.end(old, done)
	select {
	case <-done:
	default:
		t.Fatal("the waiters are not let go")
	}
	if _, first := l.begin(old); !first {
		t.Fatal("a download that ended still holds the next one")
	}
}
