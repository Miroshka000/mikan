package v3alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Level is how grave an alert is.
type Level string

const (
	Info  Level = "info"
	Warn  Level = "warn"
	Error Level = "error"
)

// levels are the levels, the gravest last.
var levels = []Level{Info, Warn, Error}

// TextMax is how many characters an alert has at most.
const TextMax = 1000

const (
	// outEvery is how often an installation's alerts go to the admin's channels.
	outEvery = time.Minute
	// lookEvery is how often the alerts that wait are looked for with nothing new: only a failure of
	// the database leaves any.
	lookEvery = 10 * time.Minute
)

// ErrInvalid refuses an alert of another level, longer than TextMax or with nothing to read in it.
var ErrInvalid = errors.New("v3alerts: not an alert")

// Notice is one message to the admin's channels: the gravest of the alerts of IID since the message
// before, the latest of equals, and how many More there were.
type Notice struct {
	IID   string
	Level Level
	Text  string
	More  int
}

// Options are what a Service works with.
type Options struct {
	Store *store.Store
	// Tell sends a notice to the admin's alert channels, and to none without an error.
	Tell func(ctx context.Context, n Notice)
	Log  *slog.Logger
	Now  func() time.Time
}

// Service keeps the alerts of addons and passes them on (Run).
type Service struct {
	Options
	wake chan struct{}
	// told is when the last message of an installation went out, for outEvery after it. Run's alone. A
	// restart of the panel forgets it: one message may come sooner then.
	told map[string]time.Time
}

func New(o Options) *Service {
	return &Service{Options: o, wake: make(chan struct{}, 1), told: map[string]time.Time{}}
}

// Send keeps an alert of iid and has it go to the admin's channels, which it does not wait for.
// v3auth.ErrNotFound: the installation is removed.
func (s *Service) Send(ctx context.Context, iid string, level Level, text string) error {
	if !slices.Contains(levels, level) || utf8.RuneCountInString(text) > TextMax {
		return ErrInvalid
	}
	if text = cleanText(text); text == "" {
		return ErrInvalid
	}
	err := s.Store.TxRC(ctx, func(q *db.Queries) error { return v3store.AddAlert(ctx, q, iid, string(level), text, s.Now()) })
	if err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

// cleanText is text without the characters that hide or reorder others, its lines kept with no more
// than one empty between two.
func cleanText(text string) string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		line = spec.CleanLine(line, TextMax)
		if line == "" && (len(lines) == 0 || lines[len(lines)-1] == "") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// List are the alerts of iid, the latest first, and whether they go to the admin's channels.
func (s *Service) List(ctx context.Context, iid string) (alerts []v3store.Alert, out bool, err error) {
	return v3store.Alerts(ctx, s.Store.Q, iid)
}

// Unread is how many alerts the admin has not seen, of each installation that has any.
func (s *Service) Unread(ctx context.Context) ([]db.CountUnreadAddonAlertsRow, error) {
	return s.Store.Q.CountUnreadAddonAlerts(ctx)
}

// Seen marks the alerts of iid up to the id upto as seen.
func (s *Service) Seen(ctx context.Context, iid string, upto int64) error {
	return s.Store.Q.MarkAddonAlertsSeen(ctx, db.MarkAddonAlertsSeenParams{Iid: iid, Upto: upto, At: s.Now().Unix()})
}

// SetOut has the alerts of iid go to the admin's channels or stay in the panel, by the admin by.
func (s *Service) SetOut(ctx context.Context, iid string, out bool, by int64) error {
	return s.Store.TxRC(ctx, func(q *db.Queries) error {
		return v3store.SetAlertsOut(ctx, q, iid, out, by, s.Now())
	})
}

// Run passes the alerts on until ctx ends, those a stop of the panel caught first.
func (s *Service) Run(ctx context.Context) {
	next := time.NewTimer(0)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-next.C:
		}
		wait, err := s.pass(ctx)
		if err != nil && ctx.Err() == nil {
			s.Log.Error("addons v3: the alerts of addons do not go to the admin's channels", "err", err)
		}
		next.Reset(wait)
	}
}

// pass sends what waits of each installation that sent nothing for outEvery, a message each, and gives
// when to look again. What it took is not taken again: an alert the channels lose stays in the panel.
func (s *Service) pass(ctx context.Context) (time.Duration, error) {
	now, wait := s.Now(), lookEvery
	held := make([]string, 0, len(s.told))
	for iid, at := range s.told {
		left := outEvery - now.Sub(at)
		if left <= 0 || left > outEvery { // past, or of a clock set back since
			delete(s.told, iid)
			continue
		}
		held, wait = append(held, iid), min(wait, left)
	}
	rows, err := s.Store.Q.TakeWaitingAddonAlerts(ctx, held)
	if err != nil {
		return outEvery, fmt.Errorf("take the alerts that wait: %w", err)
	}
	for _, n := range notices(rows) {
		s.told[n.IID], wait = now, min(wait, outEvery)
		s.Tell(ctx, n)
	}
	return wait, nil
}

// notices makes one of the alerts of each installation, which come by it and in order.
func notices(rows []db.TakeWaitingAddonAlertsRow) []Notice {
	var out []Notice
	for _, row := range rows {
		level := Level(row.Level)
		if len(out) == 0 || out[len(out)-1].IID != row.Iid {
			out = append(out, Notice{IID: row.Iid, Level: level, Text: row.Text})
			continue
		}
		n := &out[len(out)-1]
		n.More++
		if slices.Index(levels, level) >= slices.Index(levels, n.Level) {
			n.Level, n.Text = level, row.Text
		}
	}
	return out
}
