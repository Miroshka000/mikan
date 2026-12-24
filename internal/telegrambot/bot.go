package telegrambot

import (
	"context"
	"sync"
	"time"

	"mikan/internal/bottext"
)

// Bot is the screens of the bot over the addon API.
type Bot struct {
	d      Deps
	routes map[string]route

	mu sync.Mutex
	// lang is the language of the last setup read: for what is said while the panel does not answer.
	lang string
	// chats is what the chats are set up with; setting: a setup is on its way; retryAt is when one
	// that failed may be tried again; round counts the calls of Forget.
	chats   chatSetup
	round   int
	setting bool
	retryAt time.Time
	recent  setup           // the last read for what is told without an account
	faulty  map[string]bool // the admin's words the panel refused, as the card tells
	telling sync.Mutex      // held over a change of faulty and what the card is told of it, before mu

	told  toldNotices
	kassa chan struct{} // the places of the invoices that wait for a payment addon
}

func New(d Deps) *Bot {
	return &Bot{d: d, routes: table(), faulty: map[string]bool{}, kassa: make(chan struct{}, kassaCalls)}
}

// words are the bot's words in the language it had last.
func (b *Bot) words() *bottext.WordTable {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bottext.Words(b.lang)
}

// config reads the admin's setup. What the chats show is set up anew once it differs.
func (b *Bot) config(ctx context.Context) (BotConfig, error) {
	cfg, err := b.d.API.Config(ctx)
	if err != nil {
		return BotConfig{}, err
	}
	b.mu.Lock()
	b.lang = cfg.Lang
	b.mu.Unlock()
	b.mended(cfg.hasNo)
	b.follow(ctx, cfg)
	return cfg, nil
}
