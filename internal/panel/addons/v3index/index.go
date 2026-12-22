package v3index

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
)

const (
	// Every is how often the indexes are read while the panel runs.
	Every = addons.DocFresh
	// RetryAfter is how soon an install refused with catalog_stale is worth another try: a read
	// that failed is not repeated sooner.
	RetryAfter = addons.DocRetry
	// readTimeout bounds one read of a place, all its requests together; each of them has the
	// limit of the way out besides (addons.SourceTimeout).
	readTimeout = 30 * time.Second
	// pageWait is how long a page waits for an index that has not been read yet. The read goes on
	// without it, and the next ask finds what it brought.
	pageWait = 3 * time.Second
	// documentMax is the largest document of trust.yaml. v3trust holds each kind to its own limit.
	documentMax = 1 << 20
	// sweepEvery is how often the documents nothing names any more are deleted from the disk.
	sweepEvery = 24 * time.Hour
)

// The releases the catalog and the registry are published in.
const (
	catalogRelease  = "https://github.com/getmikan/marketplace/releases/latest/download/"
	registryRelease = "https://github.com/getmikan/marketplace-community/releases/latest/download/"
)

// Site is where the catalog or the registry is published and the keys it hangs on.
type Site struct {
	// URL is the address of its index.v3.json; its other documents lie next to it.
	URL    string
	Origin v3trust.Origin
}

// Catalog is the official catalog, by the keys of the build.
func Catalog() Site { return Site{URL: catalogRelease + v3trust.RootFile, Origin: v3trust.Catalog()} }

// Registry is the registry of community addons, by the key of the build.
func Registry() Site {
	return Site{URL: registryRelease + v3trust.RootFile, Origin: v3trust.Registry()}
}

// Net is the panel's way out to servers it does not trust, and what it makes of the address of a
// source. *addons.Manager has it.
type Net interface {
	SourceGet(ctx context.Context, url string, limit int64) (body []byte, status int, err error)
	SourceFile(address, file string) (string, error)
	SourceTitle(address string) string
}

// Rows is the table of the sources. *db.Queries has it.
type Rows interface {
	ListAddonSources(ctx context.Context) ([]db.AddonSource, error)
	PinAddonSourceV3(ctx context.Context, arg db.PinAddonSourceV3Params) (int64, error)
	RaiseAddonSourceSeq(ctx context.Context, arg db.RaiseAddonSourceSeqParams) error
	SetAddonSourceFetch(ctx context.Context, arg db.SetAddonSourceFetchParams) error
}

// Options are what an Index is made of.
type Options struct {
	Catalog, Registry Site
	Net               Net
	Rows              Rows
	// Dir is where the documents are kept across restarts; "" keeps them in memory alone.
	Dir string
	Log *slog.Logger
	Now func() time.Time
}

// Index is what the panel knows of the addons of protocol 3 there are. It is used by many at once.
type Index struct {
	net  Net
	rows Rows
	disk disk
	log  *slog.Logger
	now  func() time.Time

	catalog, registry *place

	mu      sync.Mutex
	sources map[int64]*place
	changed func()

	// The constants of these names, but in tests.
	pageWait, readTimeout time.Duration

	// life ends with Run: the reads that go on without their callers end with it.
	life context.Context
	stop context.CancelFunc
}

// New makes the index of the sites and of the sources in the table. Nothing is read yet.
func New(o Options) *Index {
	x := &Index{net: o.Net, rows: o.Rows, disk: disk{dir: o.Dir}, log: o.Log, now: o.Now, sources: map[int64]*place{}, changed: func() {},
		pageWait: pageWait, readTimeout: readTimeout}
	x.life, x.stop = context.WithCancel(context.Background())
	x.catalog = newPlace(o.Catalog.Origin, o.Catalog.URL, "catalog")
	x.registry = newPlace(o.Registry.Origin, o.Registry.URL, "registry")
	return x
}

// OnChange sets what is told, once Run has read the indexes or an admin a source, that one of
// them is another than before: the scanner of what is installed. It must not block.
func (x *Index) OnChange(f func()) {
	x.mu.Lock()
	x.changed = f
	x.mu.Unlock()
}

// Run reads the indexes at once and then every ten minutes until ctx ends, and once a day clears
// the disk of what they no longer name.
func (x *Index) Run(ctx context.Context) {
	defer x.stop()
	x.round(ctx)
	swept := x.now()
	pace.Tick(ctx, Every, func(ctx context.Context) {
		x.round(ctx)
		if now := x.now(); now.Sub(swept) >= sweepEvery {
			swept = now
			x.sweep(ctx)
		}
	})
}

// round reads every place anew, all at once: one that is slow or down holds up no other.
func (x *Index) round(ctx context.Context) {
	places, err := x.places(ctx)
	if err != nil {
		if ctx.Err() == nil {
			x.log.Error("addons: the sources of protocol 3", "err", err)
		}
		// The catalog and the registry need no database.
		places = []*place{x.catalog, x.registry}
	}
	var wg sync.WaitGroup
	for _, p := range places {
		wg.Go(func() { _ = x.refresh(ctx, p) }) // how it went the place keeps, and its log line is written
	}
	wg.Wait()
	x.tell(places...)
}

// tell calls OnChange's function when a chain at hand is another than when it was told last.
func (x *Index) tell(places ...*place) {
	news := false
	for _, p := range places {
		news = p.isNews() || news
	}
	if !news {
		return
	}
	x.mu.Lock()
	changed := x.changed
	x.mu.Unlock()
	changed()
}

// sweep deletes from the disk the documents no chain at hand names and the records of sources that
// are gone.
func (x *Index) sweep(ctx context.Context) {
	places, err := x.places(ctx)
	if err != nil {
		if ctx.Err() == nil {
			x.log.Error("addons: the sources of protocol 3", "err", err)
		}
		return
	}
	documents, records := map[string]bool{}, map[string]bool{}
	for _, p := range places {
		x.recall(p)
		records[p.record] = true
		p.name(documents)
	}
	if err := x.disk.sweep(documents, records, x.now().Add(-sweepEvery)); err != nil {
		x.log.Warn("addons: clear the kept documents of protocol 3", "err", err)
	}
}

// Place is where an addon is listed: the catalog, the registry, or a source by its id.
type Place struct {
	Kind     v3auth.SourceKind
	SourceID int64 // 0 for the catalog and the registry
}

// place is a Place as the panel reads it.
type place struct {
	Place
	origin v3trust.Origin
	root   string // the address of its index.v3.json
	record string // the name of its record on the disk
	// row is the source's as it was when the place was made.
	row db.AddonSource

	recalled sync.Once
	cache    addons.SignedCache[*chain]

	mu     sync.Mutex
	seen   record // the newest of its signed documents the panel has taken
	pinned bool   // the row of the source has the key of origin
	told   string // the chain OnChange was called for
}

func newPlace(o v3trust.Origin, root, record string) *place {
	return &place{Place: Place{Kind: o.Kind, SourceID: o.SourceID}, origin: o, root: root, record: record}
}

// beside is the address of a file next to the root.
func (p *place) beside(file string) string {
	return p.root[:strings.LastIndexByte(p.root, '/')+1] + file
}

func (p *place) isSource() bool { return p.Kind == v3auth.SourceThirdParty }

// atHand is the chain verified last, however old; nil for none.
func (p *place) atHand() *chain {
	if c := p.cache.Known(); c != nil {
		return *c
	}
	return nil
}

// isNews says whether the chain at hand is another than at the last call.
func (p *place) isNews() bool {
	c := p.atHand()
	if c == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	news := p.told != c.id()
	p.told = c.id()
	return news
}

// places are all there are now: the catalog, the registry and the sources by their id.
func (x *Index) places(ctx context.Context) ([]*place, error) {
	sources, err := x.sourcePlaces(ctx)
	if err != nil {
		return nil, err
	}
	return append([]*place{x.catalog, x.registry}, sources...), nil
}
