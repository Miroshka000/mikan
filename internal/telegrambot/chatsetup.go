package telegrambot

import (
	"context"
	"errors"
	"time"

	"mikan/internal/bottext"
)

// miniAppURL is the panel's placeholder of the Mini App: the bot never learns the address.
const miniAppURL = "{{mikan:mini_app}}"

// promoCodesURL is the Mini App at the field of a promo code.
const promoCodesURL = "{{mikan:mini_app#promocodes}}"

// setUpPause is how long a setup of the chats that failed is not tried again by an update.
const setUpPause = time.Minute

// chatSetup is what the command menu and the button beside the input field go by.
type chatSetup struct {
	done    bool
	lang    string
	miniApp bool
}

func setupOf(cfg BotConfig) chatSetup {
	return chatSetup{done: true, lang: cfg.Lang, miniApp: cfg.MiniApp}
}

// SetUp sets what every chat shows: the command menu and the Mini App's button beside the input
// field, in the bot's language. It does nothing when they are so already. An error means that some
// of it is not set: the caller tries again.
func (b *Bot) SetUp(ctx context.Context, cfg BotConfig) error {
	want := setupOf(cfg)
	b.mu.Lock()
	if b.setting || b.chats == want {
		b.mu.Unlock()
		return nil
	}
	b.setting = true
	b.mu.Unlock()

	w, text, url := bottext.Words(cfg.Lang), "", ""
	if cfg.MiniApp {
		text, url = w.MenuApp, miniAppURL
	}
	err := errors.Join(b.d.Client.SetCommands(ctx, w.Commands), b.d.Client.SetMenuButton(ctx, text, url))

	b.mu.Lock()
	defer b.mu.Unlock()
	b.setting = false
	if err != nil {
		b.retryAt = b.d.Now().Add(setUpPause)
		return err
	}
	b.chats = want
	return nil
}

// follow sets the chats up anew when cfg asks for something else than they have.
func (b *Bot) follow(ctx context.Context, cfg BotConfig) {
	b.mu.Lock()
	due := !b.setting && b.chats != setupOf(cfg) && !b.d.Now().Before(b.retryAt)
	b.mu.Unlock()
	if !due {
		return
	}
	// The screen the setup was read for may be done sooner.
	ctx = context.WithoutCancel(ctx)
	b.d.Go(func() {
		if err := b.SetUp(ctx, cfg); err != nil {
			b.d.Log.Warn("set up the chats", "err", err)
		}
	})
}
