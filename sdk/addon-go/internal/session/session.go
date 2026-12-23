package session

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	// handshakesPerMinute is the panel's limit; one more gets 429.
	handshakesPerMinute = 6
	// handshakeGap is the least between a session and the next handshake.
	handshakeGap = 10 * time.Second
	// handshakePauseMax bounds the pause while the panel is down: the host waits a minute for the
	// first handshake of a container.
	handshakePauseMax = 10 * time.Second
	// renewWait is how long a call waits for a new token before it gives up.
	renewWait = 30 * time.Second
)

// lateBootstrap are the pauses after bootstrap_invalid. The panel reads what the host started a
// moment later than the container runs, so the first refusals mean nothing yet.
var lateBootstrap = []time.Duration{time.Second, 3 * time.Second, 6 * time.Second, 10 * time.Second, 15 * time.Second}

// Config is what the addon says of itself in the handshake, and where its bootstrap is.
type Config struct {
	SDK           string // GoSDK, or the relay's own
	Ref, Version  string // of the manifest
	UIBundle      string // contributes.ui.bundle, "" without pages
	Features      []string
	BootstrapFile string
	Log           *slog.Logger
}

// Fatal is why the addon cannot go on until the admin or the author acts. Error is the line for
// stderr, which the admin sees as the reason of the exit.
type Fatal struct{ Code, Hint string }

func (f *Fatal) Error() string {
	if f.Hint == "" {
		return "mikan: " + f.Code
	}
	return "mikan: " + f.Code + ": " + f.Hint
}

// Session is safe for concurrent use. It works while Run does.
type Session struct {
	http   *transport.HTTP
	config Config
	log    *slog.Logger

	mu      sync.Mutex
	state   *State // nil before the first handshake
	token   redact.Secret
	renewAt time.Time
	gap     time.Duration
	last    time.Time     // the last session
	sent    []time.Time   // the handshakes the panel may have counted in the last minute
	changed chan struct{} // closed and replaced by each session
	stale   redact.Secret // the token Renew asked to replace
	fatal   *Fatal

	wake chan struct{}
	dead chan struct{} // closed with fatal set

	warned map[string]bool // deprecations in the journal already; Run's alone
}

var _ transport.Session = (*Session)(nil)

// New is a session over h; Run starts it.
func New(h *transport.HTTP, c Config) *Session {
	return &Session{http: h, config: c, log: c.Log, changed: make(chan struct{}), wake: make(chan struct{}, 1),
		dead: make(chan struct{}), warned: map[string]bool{}}
}

// Run keeps the session until ctx ends or the panel refuses it for good, with a *Fatal then.
func (s *Session) Run(ctx context.Context) error {
	for {
		if err := s.connect(ctx); err != nil {
			return err
		}
		if err := s.untilRenewal(ctx); err != nil {
			return err
		}
	}
}

// untilRenewal waits until the token is to be renewed: two thirds of its life have passed, or
// the panel took it for stale.
func (s *Session) untilRenewal(ctx context.Context) error {
	s.mu.Lock()
	renewal := time.NewTimer(time.Until(s.renewAt))
	s.mu.Unlock()
	defer renewal.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.dead:
			return s.Err()
		case <-renewal.C:
			return nil
		case <-s.wake:
			s.mu.Lock()
			asked := s.stale.Is(s.token)
			s.mu.Unlock()
			if asked {
				return nil
			}
		}
	}
}

// connect makes handshakes until one succeeds, for as long as the panel is silent or the refusal
// may pass.
func (s *Session) connect(ctx context.Context) error {
	r := refusals{pauses: transport.Backoff{Max: handshakePauseMax}}
	for {
		if err := s.pace(ctx); err != nil {
			return err
		}
		answer, err := s.try(ctx)
		if err == nil {
			s.accept(answer)
			return nil
		}
		pause, err := r.after(err)
		if err != nil {
			return s.end(err)
		}
		s.log.Warn("the handshake failed", "reason", r.last, "again_in", pause)
		if err := transport.Sleep(ctx, pause); err != nil {
			return err
		}
	}
}

// try is one handshake with the bootstrap as the file has it now. An addon that never had one is
// started wrong; under a running one the file is being written anew.
func (s *Session) try(ctx context.Context) (*handshakeAnswer, error) {
	bootstrap, err := readBootstrap(s.config.BootstrapFile)
	if err != nil {
		if s.State() != nil {
			return nil, err
		}
		return nil, &Fatal{Code: string(addonauth.CodeBootstrapInvalid), Hint: err.Error()}
	}
	answer, err := s.handshake(ctx, bootstrap)
	var broken *transport.Broken
	if !errors.As(err, &broken) || !broken.Unsent {
		s.sent = append(s.sent, time.Now())
	}
	return answer, err
}

// pace waits until the panel takes one more handshake: not sooner than the gap after a session,
// nor the seventh of a minute.
func (s *Session) pace(ctx context.Context) error {
	s.mu.Lock()
	at := s.last.Add(s.gap)
	s.mu.Unlock()
	if n := len(s.sent) - handshakesPerMinute; n >= 0 {
		s.sent = s.sent[n:]
		if room := s.sent[0].Add(time.Minute); room.After(at) {
			at = room
		}
	}
	return transport.Sleep(ctx, time.Until(at))
}

// accept takes the session of a handshake into use. The token before it lives on for the
// requests on their way: the panel keeps two.
func (s *Session) accept(a *handshakeAnswer) {
	state := a.state()
	renewIn := a.life() * 2 / 3
	s.mu.Lock()
	s.state, s.token, s.last = state, redact.NewSecret(a.Token), time.Now()
	s.renewAt, s.gap = s.last.Add(renewIn), min(handshakeGap, renewIn)
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
	s.log.Debug("session", "addon", state.Addon.IID, "epoch", state.Addon.Epoch, "grant_rev", state.Grant.Rev, "addon_api", state.AddonAPI)
	for _, d := range state.Deprecations {
		if !s.warned[d.What] {
			s.warned[d.What] = true
			s.log.Warn("the addon uses what the panel is going to drop", "what", d.What, "sunset", d.Sunset)
		}
	}
}

// refusals is what one connect has seen of failed handshakes.
type refusals struct {
	pauses transport.Backoff
	early  int  // of lateBootstrap
	stale  bool // the panel called the bootstrap stale once
	last   string
}

// after is how long to wait before the next handshake, or the *Fatal that there is none.
func (r *refusals) after(err error) (time.Duration, error) {
	r.last = err.Error()
	var fatal *Fatal
	if errors.As(err, &fatal) {
		return 0, fatal
	}
	var p *transport.Problem
	if !errors.As(err, &p) {
		return r.pauses.Next(), nil
	}
	if ends(p) {
		return 0, fatalOf(p)
	}
	switch {
	case p.Code == string(addonauth.CodeEpochStale) && !r.stale:
		// mikan addon rotate writes the bootstrap of the new epoch into the same file.
		r.stale = true
		return lateBootstrap[0], nil
	case p.Code == string(addonauth.CodeEpochStale):
		return 0, fatalOf(p)
	case transport.Passes(p.Status, p.Code):
		return max(r.pauses.Next(), p.RetryAfter), nil
	case r.early < len(lateBootstrap):
		r.early++
		return lateBootstrap[r.early-1], nil
	}
	return 0, fatalOf(p)
}

// ends tells the refusals nothing but the admin or the author lifts.
func ends(p *transport.Problem) bool {
	switch addonauth.Code(p.Code) {
	case addonauth.CodeNotApproved, addonauth.CodeGrantSuspended, addonauth.CodeGrantDigest,
		addonauth.CodeAPIUnsupported, addonauth.CodeProtocolRemoved, addonauth.CodeWrongListener:
		return true
	}
	return false
}

func fatalOf(p *transport.Problem) *Fatal {
	code := p.Code
	if code == "" {
		code = http.StatusText(p.Status)
	}
	return &Fatal{Code: code, Hint: p.Hint}
}

// end stops the session with err, a *Fatal, and gives the one it ended with first.
func (s *Session) end(err error) error {
	var f *Fatal
	if !errors.As(err, &f) {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fatal == nil {
		s.fatal = f
		close(s.dead)
	}
	return s.fatal
}

// Refused implements transport.Session.
func (s *Session) Refused(p *transport.Problem) {
	if ends(p) {
		_ = s.end(fatalOf(p))
	}
}

// Dead is closed once the session has ended for good; Err says why.
func (s *Session) Dead() <-chan struct{} { return s.dead }

// Err is the *Fatal the session ended with, nil before that.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fatal == nil {
		return nil
	}
	return s.fatal
}

// Changed is closed by the next session. Take it before State, or a session in between is missed.
func (s *Session) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// State is what the last handshake said, nil before the first.
func (s *Session) State() *State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Limits implements transport.Session.
func (s *Session) Limits() transport.Limits {
	if st := s.State(); st != nil {
		return st.Limits
	}
	return transport.Limits{}
}

// Token implements transport.Session: the token in force, or the first one once it comes.
func (s *Session) Token(ctx context.Context) (redact.Secret, error) {
	for {
		s.mu.Lock()
		token, fatal, changed := s.token, s.fatal, s.changed
		s.mu.Unlock()
		switch {
		case fatal != nil:
			return redact.Secret{}, fatal
		case token.Reveal() != "":
			return token, nil
		}
		if err := s.await(ctx, changed); err != nil {
			return redact.Secret{}, err
		}
	}
}

// Renew implements transport.Session. Whoever comes with a token that is not in force any more
// has the next one already: two sessions in a row put out a token under a waiting poll.
func (s *Session) Renew(ctx context.Context, used redact.Secret) error {
	s.mu.Lock()
	changed := s.changed
	if s.fatal == nil && !used.Is(s.token) {
		s.mu.Unlock()
		return nil
	}
	s.stale = used
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default: // asked already
	}
	return s.await(ctx, changed)
}

// await waits for the next session, but not for a panel that is gone.
func (s *Session) await(ctx context.Context, changed <-chan struct{}) error {
	limit := time.NewTimer(renewWait)
	defer limit.Stop()
	select {
	case <-changed:
		return nil
	case <-s.dead:
		return s.Err()
	case <-ctx.Done():
		return ctx.Err()
	case <-limit.C:
		return &transport.Broken{Reason: "no session with the panel", Unsent: true}
	}
}

// refreshTries bounds the handshakes of one Refresh: the first may have begun before the change.
const refreshTries = 2

// Refresh has the grant of revision rev or a later one in State.
func (s *Session) Refresh(ctx context.Context, rev int64) error {
	for range refreshTries {
		s.mu.Lock()
		token, known := s.token, s.state != nil && s.state.Grant.Rev >= rev
		s.mu.Unlock()
		if known {
			return nil
		}
		if err := s.Renew(ctx, token); err != nil {
			return err
		}
	}
	return nil
}
