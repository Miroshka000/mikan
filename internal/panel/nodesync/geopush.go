package nodesync

import (
	"context"
	"io"
	"time"

	"mikan/internal/nodeapi"
)

// geoPutter is a node's client that takes geo bases (nodeapi.Client.PutGeo).
type geoPutter interface {
	PutGeo(ctx context.Context, kind string, body io.Reader, a nodeapi.GeoAsset) error
}

// geoSend is how the last send of a base of one kind to the node went.
type geoSend struct {
	sha   string // the base the state wanted
	at    time.Time
	fails int // in a row; 0 after a send that went
}

const (
	// geoSettle: a base sent is not sent again while the node's health catches up with it.
	geoSettle = time.Minute
	// geoRetry is the pause after a failed send, doubled with each failure in a row up to
	// geoRetryMax: a node that cannot take a base is not sent tens of MiB every half minute.
	geoRetry    = 30 * time.Second
	geoRetryMax = 30 * time.Minute
)

// pushGeo sends the node the geo bases the state's rules need (want) and it does not hold,
// before the state itself: the node then applies the rules that wait for one at once. Only a
// node that knows the routing (Health.Routing) gets one. The state loop alone calls it, and
// no lock is held over the send.
func (s *Syncer) pushGeo(ctx context.Context, want *nodeapi.GeoAssets) {
	put, ok := s.node.(geoPutter)
	h := s.health.Load()
	if want == nil || s.m.geo == nil || !ok || !h.OK || h.Health.Routing == nil {
		return
	}
	now := s.m.now()
	for _, b := range []struct {
		kind string
		a    *nodeapi.GeoAsset
	}{{nodeapi.GeoSite, want.Geosite}, {nodeapi.GeoIP, want.GeoIP}} {
		if b.a == nil || h.Health.Routing.Geo[b.kind] == b.a.SHA256 || !s.geoDue(b.kind, b.a.SHA256, now) {
			continue
		}
		s.sendGeo(ctx, put, b.kind, b.a.SHA256, now)
	}
}

// geoDue says whether the base sha of kind may be sent now.
func (s *Syncer) geoDue(kind, sha string, now time.Time) bool {
	last, ok := s.geoSent[kind]
	switch {
	case !ok || last.sha != sha:
		return true
	case last.fails == 0:
		return now.Sub(last.at) >= geoSettle
	}
	wait := geoRetryMax
	if last.fails < 8 {
		wait = min(geoRetry<<(last.fails-1), geoRetryMax)
	}
	return now.Sub(last.at) >= wait
}

// sendGeo sends the node the panel's base of kind, the state wanting want, and notes how it
// went. The base is read as it is now: one the panel downloaded since the state was built is
// what the next state names.
func (s *Syncer) sendGeo(ctx context.Context, put geoPutter, kind, want string, now time.Time) {
	if s.geoSent == nil {
		s.geoSent = map[string]geoSend{}
	}
	last := s.geoSent[kind]
	a, err := s.putGeo(ctx, put, kind)
	if err != nil {
		fails := 1
		if last.sha == want {
			fails = last.fails + 1
		}
		s.geoSent[kind] = geoSend{sha: want, at: now, fails: fails}
		s.log.Warn("send geo base", "kind", kind, "sha256", want, "fails", fails, "err", err)
		return
	}
	s.geoSent[kind] = geoSend{sha: want, at: now}
	s.log.Info("geo base sent", "kind", kind, "sha256", a.SHA256, "size", a.Size)
}

func (s *Syncer) putGeo(ctx context.Context, put geoPutter, kind string) (nodeapi.GeoAsset, error) {
	r, a, err := s.m.geo.Open(kind)
	if err != nil {
		return a, err
	}
	defer r.Close()
	return a, put.PutGeo(ctx, kind, r, a)
}
