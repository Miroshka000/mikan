package tgbot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
)

// cooldownPanel refuses a new link for the limit; state is what it says about the limit.
type cooldownPanel struct {
	Backend
	state    model.ReissueState
	stateErr error
}

func (cooldownPanel) Config(context.Context) bottext.Config { return bottext.Default("ru") }

func (cooldownPanel) Context(context.Context, int64) (Account, error) {
	return Account{Links: []model.User{{ID: 7, Name: "a"}}}, nil
}

func (cooldownPanel) Reissue(context.Context, int64) error { return model.ErrReissueCooldown }

func (p cooldownPanel) ReissueState(context.Context, int64) (model.ReissueState, error) {
	return p.state, p.stateErr
}

// A new link refused for the limit says when it is back. When the panel does not say (the
// rules could not be read), the notice says it is not yet, never a made-up hour.
func TestReissueOnCooldownSaysWhenItIsBack(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	bot := func(p cooldownPanel) *Bot {
		return New(Deps{Backend: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	}

	screen, notice := bot(cooldownPanel{state: model.ReissueState{Next: now.Add(5 * time.Hour)}}).reissueAct(ctx, 1, 7)
	if want := "🔄 Новая ссылка: можно снова через 5 ч"; screen != "s" || notice != want {
		t.Fatalf("with the time: %q %q, want %q", screen, notice, want)
	}
	for _, p := range []cooldownPanel{{stateErr: errors.New("connection reset")}, {}} {
		screen, notice := bot(p).reissueAct(ctx, 1, 7)
		if screen != "s" || notice != bottext.Words("ru").NewLinkLater || strings.Contains(notice, "1 ч") {
			t.Fatalf("without the time (%v): %q %q", p.stateErr, screen, notice)
		}
	}
}
