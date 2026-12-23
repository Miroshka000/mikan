package runner

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// neverTold is no code an addon may have, so the first report differs from it.
const neverTold = "-"

// statusEvery is the least between two reports; the panel refuses one that comes sooner.
const statusEvery = 10 * time.Second

// Status tells the panel what is wrong with the addon (§12.4). The panel keeps one report of an
// installation, so of several troubles it hears the latest, and ok once none is left. It is safe
// for concurrent use.
type Status struct {
	transport *transport.Transport
	session   *session.Session
	log       *slog.Logger

	mu       sync.Mutex
	troubles []trouble
	news     chan struct{}
}

type trouble struct {
	code    string // "" for none
	message map[string]string
}

func (t trouble) is(other trouble) bool {
	return t.code == other.code && maps.Equal(t.message, other.message)
}

// Report adds a trouble by the addon's own code, or puts its message anew. The message is what the
// admin reads, in ru and en.
func (s *Status) Report(code string, message map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop(code)
	s.troubles = append(s.troubles, trouble{code, message})
	s.tell()
}

// Clear ends a trouble.
func (s *Status) Clear(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drop(code) {
		s.tell()
	}
}

func (s *Status) drop(code string) bool {
	before := len(s.troubles)
	s.troubles = slices.DeleteFunc(s.troubles, func(t trouble) bool { return t.code == code })
	return len(s.troubles) < before
}

func (s *Status) tell() {
	select {
	case s.news <- struct{}{}:
	default:
	}
}

// current is the trouble to report.
func (s *Status) current() trouble {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.troubles) == 0 {
		return trouble{}
	}
	return s.troubles[len(s.troubles)-1]
}

// run sends the reports until ctx ends. The first goes out even when all is well: a container that
// starts again is in the same epoch, and what it said before it ended is still on the card. The
// panel forgets a report with its epoch, so a trouble that goes on is told again in the next one.
func (s *Status) run(ctx context.Context) {
	told, epoch := trouble{code: neverTold}, s.session.State().Addon.Epoch
	for {
		changed := s.session.Changed()
		if now := s.session.State().Addon.Epoch; now != epoch {
			told, epoch = trouble{}, now
		}
		if now := s.current(); !now.is(told) {
			if s.send(ctx, now) {
				told = now
			}
			if transport.Sleep(ctx, statusEvery) != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-s.news:
		}
	}
}

// send gives false for a report worth sending again.
func (s *Status) send(ctx context.Context, t trouble) bool {
	body := map[string]any{"status": "ok"}
	if t.code != "" {
		body = map[string]any{"status": "degraded", "code": t.code, "message": t.message}
	}
	c, err := protocolCall("report-addon-status", "/api/v1/addon/status", body)
	if err == nil {
		_, err = s.transport.Do(ctx, c)
	}
	if err == nil {
		return true
	}
	s.log.Warn("the panel is not told of the addon's status", "code", t.code, "reason", err)
	var p *transport.Problem
	return errors.As(err, &p) && p.Status == http.StatusUnprocessableEntity
}
