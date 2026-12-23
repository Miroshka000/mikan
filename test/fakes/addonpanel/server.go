package addonpanel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

const (
	laneControl = "control"
	laneEvents  = "events"

	// pollWait bounds a poll with nothing to give, whatever it asks for: a test's server closes only
	// once its requests ended.
	pollWait = 200 * time.Millisecond
	itemLife = time.Minute
)

// Call is a call of an operation, but for those of the protocol itself.
type Call struct {
	Op               string // operationId, "" for one the SDK does not know
	Path             string
	Query            url.Values
	Key, Interaction string
	Body             string
}

// Reply is what an operation answers: Status 0 is 200, and one of 400 and more is a problem with
// Body for its code.
type Reply struct {
	Status int
	Body   any
}

// Server is the fake. Its methods may be called at any time, from any goroutine.
type Server struct {
	mu      sync.Mutex
	changed chan struct{} // closed and replaced whenever something happened
	scopes  []string
	rev     int
	lastID  int64
	waiting map[string][]map[string]any // the items by lane
	acked   int64
	polled  bool
	calls   []Call
	answers map[string]func(Call) Reply
}

// New is a panel that has granted scopes.
func New(scopes ...string) *Server {
	return &Server{changed: make(chan struct{}), scopes: scopes, rev: 1, waiting: map[string][]map[string]any{}, answers: map[string]func(Call) Reply{}}
}

// Credentials writes what the host gives a container, the bootstrap and the token of the bot, and
// returns the file of the bootstrap.
func Credentials(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bootstrap := filepath.Join(dir, "bootstrap")
	for file, credential := range map[string]string{bootstrap: "mab_test", filepath.Join(dir, "bot_token"): "1:mbt_test"} {
		if err := os.WriteFile(file, []byte(credential), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return bootstrap
}

// Answer has the operation op answer f, which may hold the call. One without an answer gets {}.
func (s *Server) Answer(op string, f func(Call) Reply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[op] = f
}

// Grant changes the grant and tells the addon.
func (s *Server) Grant(scopes ...string) {
	s.mu.Lock()
	s.scopes = scopes
	s.rev++
	rev := s.rev
	s.mu.Unlock()
	s.put(laneControl, "grant.changed", map[string]any{"rev": rev})
}

// Notify queues a notice for the bot's holder and gives the number of its item.
func (s *Server) Notify(notice any) int64 { return s.put(laneEvents, "bot.notice", notice) }

func (s *Server) put(lane, kind string, body any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastID++
	var id any = s.lastID
	if lane != laneEvents {
		id = "it_" + strconv.FormatInt(s.lastID, 10)
	}
	s.waiting[lane] = append(s.waiting[lane], map[string]any{"id": id, "lease": "l_" + strconv.FormatInt(s.lastID, 10), "lane": lane, "kind": kind,
		"deadline_ms": itemLife.Milliseconds(), "body": body})
	s.wake()
	return s.lastID
}

// wake tells everyone who waits that something happened; under the lock.
func (s *Server) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Calls are the calls so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Acked is true once the item id of the events is acked, false after d.
func (s *Server) Acked(id int64, d time.Duration) bool {
	return s.until(d, func() bool { return s.acked >= id })
}

// Polled is true once the addon, which has its session then, asked for its queue, false after d.
func (s *Server) Polled(d time.Duration) bool {
	return s.until(d, func() bool { return s.polled })
}

// until is true once is says so under the lock, false after d.
func (s *Server) until(d time.Duration, is func() bool) bool {
	timeout := time.After(d)
	for {
		s.mu.Lock()
		done, changed := is(), s.changed
		s.mu.Unlock()
		if done {
			return true
		}
		select {
		case <-changed:
		case <-timeout:
			return false
		}
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return // the addon is gone
	}
	op := operationOf(r.Method, r.URL.Path)
	switch op {
	case "create-addon-session":
		s.session(w)
	case "poll-addon-inbox":
		s.poll(w, r, raw)
	case "ack-addon-inbox":
		s.ack(w, raw)
	case "answer-addon-inbox", "extend-addon-inbox", "report-addon-status":
		w.WriteHeader(http.StatusNoContent)
	default:
		s.call(w, Call{Op: op, Path: r.URL.Path, Query: r.URL.Query(), Key: r.Header.Get("Idempotency-Key"),
			Interaction: r.Header.Get("Mikan-Interaction"), Body: string(raw)})
	}
}

var parameter = regexp.MustCompile(`\\\{[a-z_]+\\\}`)

// operationOf is the operation of a request. A path with fewer parameters goes before those it fits too.
func operationOf(method, path string) string {
	found, least := "", 0
	for _, op := range api.Operations() {
		n := strings.Count(op.Path, "{")
		if op.Method != method || found != "" && n >= least {
			continue
		}
		if regexp.MustCompile("^" + parameter.ReplaceAllString(regexp.QuoteMeta(op.Path), "[^/]+") + "$").MatchString(path) {
			found, least = op.ID, n
		}
	}
	return found
}

func (s *Server) session(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	granted := make([]map[string]any, len(s.scopes))
	for i, scope := range s.scopes {
		granted[i] = map[string]any{"scope": scope}
	}
	write(w, http.StatusOK, map[string]any{"token": "mat_test", "expires_in": 900, "addon_api": "3.0",
		"addon":  map[string]any{"iid": "telegram", "ref": "getmikan/telegram", "version": "3.0.0", "epoch": 1},
		"grant":  map[string]any{"rev": s.rev, "state": "active", "scopes": granted},
		"limits": map[string]any{"rps": 200, "mutations": 200},
		"inbox":  map[string]any{"lanes": []string{laneControl, laneEvents}, "max_wait_ms": 25000}})
}

func (s *Server) poll(w http.ResponseWriter, r *http.Request, raw []byte) {
	var asked struct {
		Lanes []string `json:"lanes"`
	}
	if json.Unmarshal(raw, &asked) != nil || len(asked.Lanes) != 1 {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	s.mu.Lock()
	if !s.polled {
		s.polled = true
		s.wake()
	}
	s.mu.Unlock()
	lane, over := asked.Lanes[0], time.After(pollWait)
	for {
		s.mu.Lock()
		items, changed := s.waiting[lane], s.changed
		if len(items) > 0 {
			items = items[:1]
			s.waiting[lane] = s.waiting[lane][1:]
		}
		s.mu.Unlock()
		if len(items) > 0 {
			write(w, http.StatusOK, map[string]any{"items": items})
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-over:
			write(w, http.StatusOK, map[string]any{"items": []any{}})
			return
		}
	}
}

func (s *Server) ack(w http.ResponseWriter, raw []byte) {
	var acked struct {
		UpTo int64 `json:"upto"`
	}
	if json.Unmarshal(raw, &acked) != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	s.mu.Lock()
	s.acked = acked.UpTo
	s.wake()
	s.mu.Unlock()
	write(w, http.StatusOK, map[string]any{"upto": acked.UpTo})
}

func (s *Server) call(w http.ResponseWriter, c Call) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	answer := s.answers[c.Op]
	s.wake()
	s.mu.Unlock()
	reply := Reply{Body: struct{}{}}
	if answer != nil {
		reply = answer(c)
	}
	switch {
	case reply.Status == 0:
		reply.Status = http.StatusOK
	case reply.Status >= http.StatusBadRequest:
		reply.Body = map[string]any{"status": reply.Status, "detail": reply.Body}
	}
	write(w, reply.Status, reply.Body)
}

func write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // an addon that left reads no answer
}
