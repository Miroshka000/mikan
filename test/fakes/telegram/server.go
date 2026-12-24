package telegram

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Config is what a test may set; the zero value works.
type Config struct {
	// Token is the only token taken, "" takes any. It is never in the journal.
	Token string
	// Bot is who getMe says the token is; without an id it is DefaultBot.
	Bot Person
	// Now is the clock of the messages' dates and of the 48 hours; nil: time.Now.
	Now func() time.Time
	// PollWait bounds a getUpdates with nothing to hand out, whatever timeout it asks for: a
	// test's server closes only once its requests ended. 0: 200 ms.
	PollWait time.Duration
	// Limited holds the bot to Telegram's limits (limits.go). A test of anything else sends faster.
	Limited bool
}

// DefaultBot is the bot of a Config without one.
var DefaultBot = Person{ID: 1, FirstName: "Mikan", Username: "mikan_test_bot"}

const (
	defaultPollWait = 200 * time.Millisecond
	// maxBody bounds a call: Telegram takes files of 50 MB from a bot.
	maxBody = 64 << 20
	// firstUpdate is the id before the first update's.
	firstUpdate = 1000
)

// Refusal is an answer of Telegram that is not ok; the answer's HTTP status is Code.
type Refusal struct {
	Code        int
	Description string
	RetryAfter  int   // seconds, of a 429
	MigrateTo   int64 // the supergroup the chat became
}

// The refusals tests ask for most.
var (
	Blocked  = Refusal{Code: http.StatusForbidden, Description: "Forbidden: bot was blocked by the user"}
	Conflict = Refusal{Code: http.StatusConflict, Description: "Conflict: terminated by other getUpdates request; make sure that only one bot instance is running"}
)

// TooMany is Telegram's 429 with a pause of so many seconds.
func TooMany(seconds int) Refusal {
	return Refusal{Code: http.StatusTooManyRequests, Description: fmt.Sprintf("Too Many Requests: retry after %d", seconds), RetryAfter: seconds}
}

func badRequest(description string) *Refusal {
	return &Refusal{Code: http.StatusBadRequest, Description: "Bad Request: " + description}
}

// refusing is a refusal a test asked for: for so many calls, 0: until Allow.
type refusing struct {
	Refusal
	left int
}

// Server is the fake. Its methods may be called at any time, from any goroutine.
type Server struct {
	cfg Config

	mu      sync.Mutex
	changed chan struct{} // closed and replaced whenever something happened: wakes the waiting

	updates    []update // not confirmed yet
	lastUpdate int64
	offsets    []int64

	chats       map[int64]*chat
	messages    map[messageKey]*message
	lastMessage int64
	files       map[string]*file // by file_id
	lastFile    int
	invoices    map[string]*invoice // by link
	checkouts   map[string]checkout // by pre_checkout_query id
	payments    map[string]*payment // by charge
	lastPay     int
	menu        any // as setChatMenuButton left it
	commands    any // as setMyCommands left them
	all         *allowance
	paces       map[int64]*allowance // by chat, of those the bot wrote to

	calls   []Call
	unknown []string
	refuse  map[string]*refusing
	answers map[string]func(Call) (any, *Refusal)
}

// New is a Telegram nobody has written to yet.
func New(cfg Config) *Server {
	if cfg.Bot.ID == 0 {
		cfg.Bot = DefaultBot
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PollWait <= 0 {
		cfg.PollWait = defaultPollWait
	}
	return &Server{cfg: cfg, changed: make(chan struct{}), lastUpdate: firstUpdate, chats: map[int64]*chat{}, messages: map[messageKey]*message{},
		files: map[string]*file{}, invoices: map[string]*invoice{}, checkouts: map[string]checkout{}, payments: map[string]*payment{}, refuse: map[string]*refusing{},
		answers: map[string]func(Call) (any, *Refusal){}, all: newAllowance(allRate, allBurst, cfg.Now()), paces: map[int64]*allowance{}}
}

// Download is the name Answer has for the downloads of files: f may hold or break one, and what it gives
// is not read.
const Download = "a download"

// Refuse makes the next calls of method answer r: so many of them, 0 all until Allow.
func (s *Server) Refuse(method string, r Refusal, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse[method] = &refusing{Refusal: r, left: times}
}

// Allow ends what Refuse asked for method.
func (s *Server) Allow(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refuse, method)
}

// Answer makes f answer method, one the fake does not know or knows otherwise. f runs outside
// the fake's lock, so it may hold the call or ask the fake. A nil f ends it.
func (s *Server) Answer(method string, f func(Call) (any, *Refusal)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[method] = f
}

// ServeHTTP is api.telegram.org: /bot<token>/<method> and /file/bot<token>/<path>.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, "/file/bot"); ok {
		s.serveFile(w, rest)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	token, method, cut := strings.Cut(rest, "/")
	if !ok || !cut || method == "" || strings.Contains(method, "/") {
		respond(w, nil, &Refusal{Code: http.StatusNotFound, Description: "Not Found"})
		return
	}
	if !s.tokenOK(token) {
		respond(w, nil, &Refusal{Code: http.StatusUnauthorized, Description: "Unauthorized"})
		return
	}
	call, err := readCall(method, http.MaxBytesReader(w, r.Body, maxBody), r)
	if err != nil {
		respond(w, nil, badRequest(err.Error()))
		return
	}
	result, refused := s.answer(r, call)
	respond(w, result, refused)
}

func (s *Server) tokenOK(token string) bool {
	return token != "" && (s.cfg.Token == "" || token == s.cfg.Token)
}

// answer is Telegram's answer to a call, which is in the journal by then. getMe and getUpdates
// stay out of the journal: a bot asks them all the time.
func (s *Server) answer(r *http.Request, call Call) (any, *Refusal) {
	switch call.Method {
	case "getMe":
		if refused := s.asked(call.Method); refused != nil {
			return nil, refused
		}
		return s.cfg.Bot.bot(), nil
	case "getUpdates":
		return s.poll(r.Context(), call)
	}
	s.mu.Lock()
	if f := s.answers[call.Method]; f != nil && s.refuse[call.Method] == nil {
		s.mu.Unlock()
		result, refused := f(call)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.record(call, refused)
		return result, refused
	}
	defer s.mu.Unlock()
	result, refused := s.do(call)
	s.record(call, refused)
	return result, refused
}

// do is the fake's own answer, under its lock.
func (s *Server) do(call Call) (any, *Refusal) {
	if refused := s.refusal(call.Method); refused != nil {
		return nil, refused
	}
	do, known := methods[call.Method]
	if !known {
		s.unknown = append(s.unknown, call.Method)
		return nil, &Refusal{Code: http.StatusNotFound, Description: "Not Found"}
	}
	return do(s, call)
}

// asked is refusal for a caller that holds no lock.
func (s *Server) asked(method string) *Refusal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refusal(method)
}

// refusal is what Refuse asked for this call of method, nil: nothing.
func (s *Server) refusal(method string) *Refusal {
	r := s.refuse[method]
	if r == nil {
		return nil
	}
	if r.left > 0 {
		if r.left--; r.left == 0 {
			delete(s.refuse, method)
		}
	}
	refused := r.Refusal
	return &refused
}

// respond writes an answer in the Bot API's shape.
func respond(w http.ResponseWriter, result any, refused *Refusal) {
	w.Header().Set("Content-Type", "application/json")
	answer := map[string]any{"ok": true, "result": result}
	if refused != nil {
		answer = map[string]any{"ok": false, "error_code": refused.Code, "description": refused.Description}
		parameters := map[string]any{}
		if refused.RetryAfter > 0 {
			parameters["retry_after"] = refused.RetryAfter
		}
		if refused.MigrateTo != 0 {
			parameters["migrate_to_chat_id"] = refused.MigrateTo
		}
		if len(parameters) > 0 {
			answer["parameters"] = parameters
		}
		w.WriteHeader(refused.Code)
	}
	_ = json.NewEncoder(w).Encode(answer) // a caller that left reads no answer
}

// serveFile is a download: rest is <token>/<path>, the path getFile gave.
func (s *Server) serveFile(w http.ResponseWriter, rest string) {
	token, path, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	if f := s.answers[Download]; f != nil {
		s.mu.Unlock()
		f(Call{Method: Download})
		s.mu.Lock()
	}
	var found *file
	for _, f := range s.files {
		if f.path == path {
			found = f
		}
	}
	s.mu.Unlock()
	if !s.tokenOK(token) || found == nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(found.data) // a caller that left reads no answer
}

// wake tells everyone who waits that something happened; under the lock.
func (s *Server) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// wait is true once ok is, asked under the lock whenever something happens; false after d.
func (s *Server) wait(d time.Duration, ok func() bool) bool {
	timeout := time.NewTimer(d)
	defer timeout.Stop()
	for {
		s.mu.Lock()
		reached, changed := ok(), s.changed
		s.mu.Unlock()
		if reached {
			return true
		}
		select {
		case <-changed:
		case <-timeout.C:
			return false
		}
	}
}
