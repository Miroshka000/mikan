package model

import (
	"database/sql"
	"testing"
)

// A device priced by the day costs its price for 30 days, rounded up to the unit the price is
// written in: a whole ruble for a price in whole rubles, a kopeck for one with kopecks, a star.
// Without the switch, or for a term without an end, it costs its price whatever the days.
func TestDevicePrices(t *testing.T) {
	price := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	byDays := Tariff{DevicePriceStars: price(40), DevicePriceRub: price(4900), DevicePriceByDays: true}
	kopecks := Tariff{DevicePriceRub: price(4990), DevicePriceByDays: true}
	cheapest := Tariff{DevicePriceStars: price(1), DevicePriceRub: price(100), DevicePriceByDays: true}
	flat := byDays
	flat.DevicePriceByDays = false
	for _, c := range []struct {
		name       string
		t          Tariff
		days       int64
		stars, rub sql.NullInt64
	}{
		{"30 days: the price", byDays, 30, price(40), price(4900)},
		{"17 days: 22.67 ★ and 27.77 ₽ up", byDays, 17, price(23), price(2800)},
		{"7 days: 9.33 ★ and 11.43 ₽ up", byDays, 7, price(10), price(1200)},
		{"90 days: three times", byDays, 90, price(120), price(14700)},
		{"365 days: 486.67 ★ and 596.17 ₽ up", byDays, 365, price(487), price(59700)},
		{"a term without an end: the price", byDays, 0, price(40), price(4900)},
		{"centuries: counted as 100 years", byDays, 1 << 40, price(48667), price(5961700)},
		{"kopecks in the price: up to a kopeck, no price in Stars stays none", kopecks, 17, sql.NullInt64{}, price(2828)},
		{"kopecks in the price, 90 days: exact", kopecks, 90, sql.NullInt64{}, price(14970)},
		{"the cheapest price: never under a unit", cheapest, 1, price(1), price(100)},
		{"not by the day: the price for any term", flat, 365, price(40), price(4900)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if stars, rub := DevicePrices(c.t, c.days); stars != c.stars || rub != c.rub {
				t.Fatalf("%d days: %v ★ %v kop., want %v ★ %v kop.", c.days, stars, rub, c.stars, c.rub)
			}
		})
	}
}

// A renewal that keeps the bought devices costs them for the days of its term when the tariff
// prices them by the day, and once per renewal otherwise; nothing when they do not stay, or the
// renewal moves the subscription to another tariff, and then it keeps none of them.
func TestRenewalExtras(t *testing.T) {
	price := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	tariff := Tariff{ID: 2, DevicePriceStars: price(40), DevicePriceRub: price(4900), DevicePriceByDays: true}
	u := User{TariffID: price(2), ExtraDevices: 2}
	keep := Config{ExtraDevicesKeep: true}
	for _, c := range []struct {
		name       string
		cfg        Config
		u          User
		t          Tariff
		days       int64
		stars, rub int64
		kept       int64
	}{
		{"90 days by the day", keep, u, tariff, 90, 240, 29400, 2},
		{"3 days by the day: no minimum", keep, u, tariff, 3, 8, 1000, 2},
		{"a term without an end by the day", keep, u, tariff, 0, 80, 9800, 2},
		{"not by the day: once", keep, u, Tariff{ID: 2, DevicePriceStars: price(40), DevicePriceRub: price(4900)}, 90, 80, 9800, 2},
		{"the devices do not stay", Config{}, u, tariff, 90, 0, 0, 0},
		{"another tariff", keep, u, Tariff{ID: 3, DevicePriceStars: price(40), DevicePriceByDays: true}, 90, 0, 0, 0},
		{"no devices bought", keep, User{TariffID: price(2)}, tariff, 90, 0, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if stars, rub := RenewalExtras(c.cfg, c.u, c.t, c.days); stars != c.stars || rub != c.rub {
				t.Fatalf("%d ★ %d kop., want %d ★ %d kop.", stars, rub, c.stars, c.rub)
			}
			if kept := KeptDevices(c.cfg, c.u, c.t.ID); kept != c.kept {
				t.Fatalf("it keeps %d devices, want %d", kept, c.kept)
			}
		})
	}
}
