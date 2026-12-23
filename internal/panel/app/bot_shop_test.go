package app

import "testing"

func TestBotShop(t *testing.T) {
	playAll(t, "buy", "renew", "packages", "extra-device", "empty-shop", "trial", "balance", "currencies")
}
