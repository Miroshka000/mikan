package tgbot

import (
	"context"
	"testing"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
)

type testerBackend struct {
	Backend
	shop Shop
}

func (b testerBackend) Shop() Shop                        { return b.shop }
func (b testerBackend) MiniAppURL(context.Context) string { return "" }
func (b testerBackend) SupportURL(context.Context) string { return "" }

type testerShop struct {
	Shop
	open bool
}

func (s testerShop) TrialOpen(context.Context, int64) bool { return s.open }
func (s testerShop) TrialOffer(context.Context, int64) (model.TrialOffer, model.Available, bool) {
	return model.TrialOffer{}, model.Available{}, false
}
func (s testerShop) FreeOffer(context.Context, int64) (model.FreeOffer, bool) {
	return model.FreeOffer{}, false
}
func (s testerShop) Config(context.Context) model.Config { return model.Config{} }

func TestMenuShowsTrialButtonWhenOpen(t *testing.T) {
	b := &Bot{d: Deps{Backend: testerBackend{shop: testerShop{open: true}}}}
	kb := b.menu(context.Background(), bottext.Config{Lang: "ru"}, bottext.Words("ru"), 777000111, 1)
	found := false
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if btn.CallbackData == "tr" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected trial button (callback 'tr') in menu when TrialOpen is true")
	}
}
