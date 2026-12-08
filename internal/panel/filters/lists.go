package filters

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mikan/internal/panel/safefetch"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The ingress lists: plain-text lists of the networks scanners come from, at https addresses
// the admin gives. The panel downloads them, never the nodes, keeps the last good download of
// each (ingress_lists, ingress_list_networks) and the nodes refuse connections from their
// networks along with the ingress filter's deny list (ListsCache.Merge). A download that fails
// leaves the last good one in force.

const (
	// MaxLists bounds the lists, MaxListsNetworks the networks the enabled ones add to the
	// nodes' deny list together.
	MaxLists         = 20
	MaxListsNetworks = 50_000
	MaxListName      = 60
	// RefreshEvery is how often a list is downloaded again; one whose last attempt failed is
	// tried again after retryEvery.
	RefreshEvery = 6 * time.Hour
	retryEvery   = 30 * time.Minute
	// listsTick is how often the worker looks for the lists that are due.
	listsTick = 5 * time.Minute
	// fetchParallel bounds the downloads made at once, the worker's and the admin's together:
	// each may hold some twenty megabytes while a 2 MiB list of single addresses is read.
	fetchParallel = 2
)

// What the admin's requests are refused with, besides the problems of an address
// (listfetch.go).
var (
	ErrListNotFound = errors.New("filters: no such ingress list")
	ErrListLimit    = errors.New("filters: too many ingress lists")
	ErrListName     = errors.New("filters: the list's name is blank or too long")
	ErrListURLTaken = errors.New("filters: a list has this address already")
	ErrListTotal    = errors.New("filters: the enabled lists would hold too many networks")
	ErrListWide     = errors.New("filters: the enabled lists would refuse too much of the internet together")
)

type ListsDeps struct {
	Store *store.Store
	// Changed tells the nodes that the networks they refuse may have changed (nodesync's
	// SlotsChanged); nil tells no one.
	Changed func()
	// Resolve looks up the names among the panel's and its nodes' addresses, which the lists
	// never refuse (listown.go); nil asks the system's resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Log     *slog.Logger
	Now     func() time.Time
	Version string // the panel's, in the User-Agent of a download
}

// Lists keeps the ingress lists and downloads them.
type Lists struct {
	st      *store.Store
	fetch   *safefetch.Client
	changed func()
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	log     *slog.Logger
	now     func() time.Time
	wake    chan struct{}
	// slots holds a download while it is fetched and read: fetchParallel at once, the
	// worker's and the admin's together.
	slots chan struct{}

	mu       sync.Mutex
	inflight map[download]chan struct{} // the downloads under way, closed when done
}

func NewLists(d ListsDeps) *Lists {
	return newLists(d, safefetch.Options{Agent: "mikan-panel/" + d.Version})
}

func newLists(d ListsDeps, o safefetch.Options) *Lists {
	changed := d.Changed
	if changed == nil {
		changed = func() {}
	}
	resolve := d.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	return &Lists{st: d.Store, fetch: safefetch.New(o), changed: changed, resolve: resolve, log: d.Log, now: d.Now,
		wake: make(chan struct{}, 1), slots: make(chan struct{}, fetchParallel), inflight: map[download]chan struct{}{}}
}

// ListInput is what the admin sets of a list.
type ListInput struct {
	Name    string
	URL     string
	Enabled bool
}

// ListPatch is a change of a list: what is set, and nothing else.
type ListPatch struct {
	Name    *string
	URL     *string
	Enabled *bool
}

// normalize trims what the admin typed and says what is wrong with it, the name first.
func (l *Lists) normalize(in *ListInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > MaxListName {
		return ErrListName
	}
	in.URL = strings.TrimSpace(in.URL)
	return l.fetch.CheckURL(in.URL)
}

// nodesSee is what the nodes refuse of a list: its download while it is on, nothing otherwise.
func nodesSee(r db.IngressList) string {
	if !r.Enabled {
		return ""
	}
	return r.Sha256
}

func (l *Lists) List(ctx context.Context) ([]db.IngressList, error) {
	return l.st.Q.ListIngressLists(ctx)
}

// Create adds a list; one that is on is downloaded by the worker at once.
func (l *Lists) Create(ctx context.Context, in ListInput) (db.IngressList, error) {
	if err := l.normalize(&in); err != nil {
		return db.IngressList{}, err
	}
	var row db.IngressList
	err := l.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountIngressLists(ctx)
		if err != nil {
			return err
		}
		if n >= MaxLists {
			return ErrListLimit
		}
		row, err = q.CreateIngressList(ctx, db.CreateIngressListParams{Name: in.Name, Url: in.URL, Enabled: in.Enabled, CreatedAt: l.now().Unix()})
		if store.IsUnique(err) {
			return ErrListURLTaken
		}
		return err
	})
	if err != nil {
		return db.IngressList{}, err
	}
	if row.Enabled {
		l.wakeUp()
	}
	return row, nil
}

// Update changes a list. Another address starts it again, without what came from the old
// one; turning it on is refused when its networks would pass MaxListsNetworks with the others,
// or refuse more of the internet than maxTotalSpan4 or maxTotalSpan6 with them (fitsSpan).
func (l *Lists) Update(ctx context.Context, id int64, p ListPatch) (db.IngressList, error) {
	var was, row db.IngressList
	err := l.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if was, err = l.get(ctx, q, id); err != nil {
			return err
		}
		in := patched(was, p)
		if err := l.normalize(&in); err != nil {
			return err
		}
		if err := prepareUpdate(ctx, q, was, in); err != nil {
			return err
		}
		row, err = q.UpdateIngressList(ctx, db.UpdateIngressListParams{ID: id, Name: in.Name, Url: in.URL, Enabled: in.Enabled})
		if store.IsUnique(err) {
			return ErrListURLTaken
		}
		return err
	})
	if err != nil {
		return db.IngressList{}, err
	}
	if nodesSee(was) != nodesSee(row) {
		l.changed()
	}
	// A list turned on may be due, one at a new address is.
	if row.Enabled && (!was.Enabled || row.CheckedAt == 0) {
		l.wakeUp()
	}
	return row, nil
}

func patched(cur db.IngressList, p ListPatch) ListInput {
	in := ListInput{Name: cur.Name, URL: cur.Url, Enabled: cur.Enabled}
	if p.Name != nil {
		in.Name = *p.Name
	}
	if p.URL != nil {
		in.URL = *p.URL
	}
	if p.Enabled != nil {
		in.Enabled = *p.Enabled
	}
	return in
}

// prepareUpdate drops the download of a list given another address, and checks the totals of
// a list being turned on with the download it kept while it was off: else turning a list off,
// downloading it and turning it on again would get past them.
func prepareUpdate(ctx context.Context, q *db.Queries, was db.IngressList, in ListInput) error {
	if in.URL != was.Url {
		if err := q.ResetIngressList(ctx, was.ID); err != nil {
			return err
		}
		return q.DeleteIngressListNetworks(ctx, was.ID)
	}
	if !in.Enabled || was.Enabled {
		return nil
	}
	if err := q.LockIngressListsTotal(ctx); err != nil {
		return err
	}
	if err := fitsTotal(ctx, q, was.ID, was.NetworkCount); err != nil {
		return err
	}
	text, err := q.GetIngressListNetworks(ctx, was.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // nothing downloaded yet: the download is checked when it comes (verdict)
	}
	if err != nil {
		return err
	}
	return fitsSpan(ctx, q, was.ID, newNetSet(parseStored(text)))
}

// Delete removes a list with its download.
func (l *Lists) Delete(ctx context.Context, id int64) error {
	row, err := l.st.Q.DeleteIngressList(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrListNotFound
	}
	if err != nil {
		return err
	}
	if nodesSee(row) != "" {
		l.changed()
	}
	return nil
}

// Refresh downloads a list now and keeps what came, or why nothing did: the row it returns
// says which. A download of the same list from the same address under way is waited for, not
// made twice; one from the address the list had before does not count.
func (l *Lists) Refresh(ctx context.Context, id int64) (db.IngressList, error) {
	cur, err := l.get(ctx, l.st.Q, id)
	if err != nil {
		return db.IngressList{}, err
	}
	key := download{id: id, url: cur.Url}
	done, first := l.begin(key)
	if !first {
		select {
		case <-done:
		case <-ctx.Done():
			return db.IngressList{}, ctx.Err()
		}
		return l.get(ctx, l.st.Q, id)
	}
	defer l.end(key, done)
	d, status, err := l.fetchList(ctx, cur.Url)
	// Only a failure with a code is the list's; anything else keeps nothing.
	code := failCode(err)
	if err != nil && code == "" {
		return db.IngressList{}, err
	}
	return l.keep(ctx, cur, d, status, code)
}

// fetchList fetches the list at url and reads it, in one of the slots.
func (l *Lists) fetchList(ctx context.Context, url string) (listDigest, int, error) {
	select {
	case l.slots <- struct{}{}:
	case <-ctx.Done():
		return listDigest{}, 0, ctx.Err()
	}
	defer func() { <-l.slots }()
	body, status, err := getList(ctx, l.fetch, url)
	if err != nil {
		return listDigest{}, status, err
	}
	d, err := digestList(body)
	return d, status, err
}

// download is a download under way: of which list, from where.
type download struct {
	id  int64
	url string
}

func (l *Lists) begin(key download) (chan struct{}, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if done, ok := l.inflight[key]; ok {
		return done, false
	}
	done := make(chan struct{})
	l.inflight[key] = done
	return done, true
}

func (l *Lists) end(key download, done chan struct{}) {
	l.mu.Lock()
	delete(l.inflight, key)
	l.mu.Unlock()
	close(done)
}

// keep stores how a download of cur went: its networks, or the code of its failure (code)
// beside the last good ones. A list given another address meanwhile is left as it is: the
// download is the old address's.
func (l *Lists) keep(ctx context.Context, cur db.IngressList, d listDigest, status int, code string) (db.IngressList, error) {
	at := l.now().Unix()
	var was, row db.IngressList
	err := l.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if was, err = l.get(ctx, q, cur.ID); err != nil || was.Url != cur.Url {
			row = was
			return err
		}
		failed, err := verdict(ctx, q, was, d, code)
		if err != nil {
			return err
		}
		if failed != "" {
			row, err = q.FailIngressList(ctx, db.FailIngressListParams{ID: cur.ID, CheckedAt: at, LastError: failed, ResponseCode: int32(status)})
			return err
		}
		row, err = storeDigest(ctx, q, was, d, status, at)
		return err
	})
	if err != nil {
		return db.IngressList{}, err
	}
	l.logDownload(row, at)
	if nodesSee(was) != nodesSee(row) {
		l.changed()
	}
	return row, nil
}

// verdict is the code a download is not taken with: its own failure, FailTotal for a list that
// is on and would pass MaxListsNetworks with the other enabled lists, or FailTotalWide for one
// that would refuse too much of the internet with them (fitsSpan).
func verdict(ctx context.Context, q *db.Queries, was db.IngressList, d listDigest, code string) (string, error) {
	if code != "" || !was.Enabled {
		return code, nil
	}
	if err := q.LockIngressListsTotal(ctx); err != nil {
		return "", err
	}
	err := fitsTotal(ctx, q, was.ID, int32(d.count))
	if err == nil {
		err = fitsSpan(ctx, q, was.ID, d.set)
	}
	switch {
	case errors.Is(err, ErrListTotal):
		return FailTotal, nil
	case errors.Is(err, ErrListWide):
		return FailTotalWide, nil
	}
	return "", err
}

// storeDigest keeps a good download; its networks are written again only when they changed.
func storeDigest(ctx context.Context, q *db.Queries, was db.IngressList, d listDigest, status int, at int64) (db.IngressList, error) {
	if d.sum != was.Sha256 {
		if err := q.SetIngressListNetworks(ctx, db.SetIngressListNetworksParams{ListID: was.ID, Networks: d.text}); err != nil {
			return db.IngressList{}, err
		}
	}
	return q.StoreIngressList(ctx, db.StoreIngressListParams{ID: was.ID, NetworkCount: int32(d.count), Skipped: int32(d.skipped),
		Sha256: d.sum, ResponseCode: int32(status), At: at})
}

// logDownload says how a download went; the address's path and query are left out of the
// log, as they may hold a token.
func (l *Lists) logDownload(row db.IngressList, at int64) {
	if row.CheckedAt != at {
		return
	}
	host := ""
	if u, err := url.Parse(row.Url); err == nil {
		host = u.Host
	}
	if row.LastError != "" {
		l.log.Warn("ingress list not downloaded, the last good download stays", "id", row.ID, "host", host, "reason", row.LastError, "status", row.ResponseCode)
		return
	}
	l.log.Info("ingress list downloaded", "id", row.ID, "host", host, "networks", row.NetworkCount, "skipped", row.Skipped)
}

// fitsTotal refuses with ErrListTotal a list id of count networks that would pass
// MaxListsNetworks with the other enabled lists.
func fitsTotal(ctx context.Context, q *db.Queries, id int64, count int32) error {
	others, err := q.CountIngressListNetworks(ctx, id)
	if err != nil {
		return err
	}
	if others+int64(count) > MaxListsNetworks {
		return ErrListTotal
	}
	return nil
}

// fitsSpan refuses with ErrListWide a list id of the networks set that, merged with the other
// enabled lists' downloads, would refuse more than maxTotalSpan4 IPv4 addresses or
// maxTotalSpan6 IPv6 /32 networks. The downloads are kept with the protected networks cut out
// already, so the union weighs what the nodes would refuse.
func fitsSpan(ctx context.Context, q *db.Queries, id int64, set netSet) error {
	others, err := q.ListOtherEnabledIngressNetworks(ctx, id)
	if err != nil {
		return err
	}
	sets := make([]netSet, 0, len(others)+1)
	sets = append(sets, set)
	for _, text := range others {
		sets = append(sets, newNetSet(parseStored(text)))
	}
	if set = unionAll(sets...); set.size4() > maxTotalSpan4 || set.size6() > maxTotalSpan6 {
		return ErrListWide
	}
	return nil
}

func (l *Lists) get(ctx context.Context, q *db.Queries, id int64) (db.IngressList, error) {
	row, err := q.GetIngressList(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrListNotFound
	}
	return row, err
}

// NodesChanged wakes the worker after a node was added or given another address: it looks the
// names among the nodes' addresses up at once (refreshNames), so the lists spare a node given
// by name without waiting for the next tick.
func (l *Lists) NodesChanged() { l.wakeUp() }

// wakeUp has the worker look for the lists that are due now: one just added or turned on.
func (l *Lists) wakeUp() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Run looks up the names of the panel and its nodes and downloads the lists that are due at
// start, then every listsTick and whenever a list was added or turned on, until ctx is done.
// The names go first, so that the first download of a list already spares them. The downloads
// of one pass run fetchParallel at a time and end before the next pass.
func (l *Lists) Run(ctx context.Context) {
	tick := time.NewTicker(listsTick)
	defer tick.Stop()
	for {
		l.refreshNames(ctx)
		l.refreshDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-l.wake:
		}
	}
}

func (l *Lists) refreshDue(ctx context.Context) {
	rows, err := l.st.Q.ListIngressLists(ctx)
	if err != nil {
		if ctx.Err() == nil {
			l.log.Error("ingress lists", "err", err)
		}
		return
	}
	now := l.now().Unix()
	var wg sync.WaitGroup
	for _, r := range rows {
		if !due(r, now) {
			continue
		}
		// Refresh waits for one of the slots: fetchParallel downloads at once.
		wg.Go(func() {
			if _, err := l.Refresh(ctx, r.ID); err != nil && !errors.Is(err, ErrListNotFound) && ctx.Err() == nil {
				l.log.Error("ingress list", "id", r.ID, "err", err)
			}
		})
	}
	wg.Wait()
}

// due says whether the worker downloads r now: a list that is on and was never tried, or was
// tried RefreshEvery ago (retryEvery after a failure). A clock that went back makes it due too.
func due(r db.IngressList, now int64) bool {
	if !r.Enabled {
		return false
	}
	every := RefreshEvery
	if r.LastError != "" {
		every = retryEvery
	}
	return r.CheckedAt == 0 || now < r.CheckedAt || now-r.CheckedAt >= int64(every/time.Second)
}
