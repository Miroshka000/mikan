package notice

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/textutil"
)

// Interactions gives an installation the interactions of what it is told (holder.Holder).
type Interactions interface {
	Issue(ctx context.Context, q *db.Queries, iid string, src v3auth.InteractionSource, seeds []holder.Seed, ttl time.Duration) ([]holder.Issued, error)
	// Notify gives it the calls of the notices without one.
	Notify(iid string, seeds []holder.Seed, ttl time.Duration)
}

// Deps are what a Source asks. All are required.
type Deps struct {
	Settings     *settings.Settings
	Interactions Interactions
	// Available is how a subscriber can pay now.
	Available func(ctx context.Context) billing.Available
	Log       *slog.Logger
	Now       func() time.Time
}

// Source makes the notices of the feed for the installation that holds the bot.
type Source struct {
	d Deps
}

var _ v3store.NoticeSource = (*Source)(nil)

// New is the source over d.
func New(d Deps) *Source { return &Source{d: d} }

// Open implements v3store.NoticeSource.
func (s *Source) Open(ctx context.Context, iid string) (v3store.Notices, error) {
	holds, err := holder.Slot(ctx, s.d.Settings)
	if err != nil || holds != iid {
		return nil, err
	}
	setup, err := s.setup(ctx)
	if err != nil {
		return nil, err
	}
	closed, err := holder.ClosedChat(ctx, s.d.Settings)
	if err != nil {
		return nil, err
	}
	return &round{d: s.d, iid: iid, closed: closed, now: s.d.Now(), words: bottext.Words(setup.Lang), notify: setup.Notify, available: s.d.Available(ctx)}, nil
}

// setup is the part of the admin's setup of the bot (tgate.KeyConfig) the notices go by.
type setup struct {
	Lang   string         `json:"lang"`
	Notify bottext.Notify `json:"notify"`
}

// setup reads the setup over the defaults, as tgate.ReadSetup does, but fails when the database does:
// the defaults would send what the admin switched off.
func (s *Source) setup(ctx context.Context) (setup, error) {
	lang, err := s.d.Settings.Lang(ctx)
	if err != nil {
		return setup{}, err
	}
	def := bottext.Default(textutil.ByLang(lang, "ru", "en"))
	v := setup{Lang: def.Lang, Notify: def.Notify}
	raw, saved, err := s.d.Settings.Raw(ctx, tgate.KeyConfig)
	if err != nil || !saved {
		return v, err
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		s.d.Log.Warn("addons: the setup of the bot does not read, the notices go by the default one", "err", err)
		return setup{Lang: def.Lang, Notify: def.Notify}, nil
	}
	return v, nil
}
