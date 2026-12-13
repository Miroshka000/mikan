package billing

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// The tariff's gift comes with every payment for it, a grant of that payment: the
// purchase gives it, a renewal gives it again, and a refund takes back the one of the
// payment refunded.
func TestTariffGiftsComeWithThePayment(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := e.st.Q
	_, err := e.st.DB.ExecContext(ctx, "UPDATE tariffs SET traffic_limit = $1 WHERE id = $2", int64(100)<<30, e.sale.ID)
	must(t, err)
	sale, err := q.GetTariff(ctx, e.sale.ID)
	must(t, err)
	pk := domain.NewPackages(e.st, func() time.Time { return e.now })
	gift, err := pk.Create(ctx, domain.PackageInput{Name: "bonus", Bytes: 20 * domain.GiB, Lifetime: domain.LifetimeUsed})
	must(t, err)
	must(t, e.st.Tx(ctx, func(q *db.Queries) error { return domain.SetTariffGifts(ctx, q, sale, []int64{gift.ID}) }))

	p := e.buy(0, "ch-gift")
	gs, err := q.ListUserGrants(ctx, p.UserID.Int64)
	must(t, err)
	if len(gs) != 1 || gs[0].Source != domain.SourceGift || gs[0].PaymentID.Int64 != p.ID || gs[0].Bytes != 20*domain.GiB {
		t.Fatalf("the purchase's gift: %+v", gs)
	}

	p2 := e.buy(p.UserID.Int64, "ch-gift-2")
	if gs, _ = q.ListUserGrants(ctx, p.UserID.Int64); len(gs) != 2 {
		t.Fatalf("a renewal gives the gift again: %+v", gs)
	}
	_, err = e.s.Refund(ctx, p2.ID)
	must(t, err)
	if gs, _ = q.ListUserGrants(ctx, p.UserID.Int64); len(gs) != 1 || gs[0].PaymentID.Int64 != p.ID {
		t.Fatalf("a refund takes back its payment's gift alone: %+v", gs)
	}
}

// What a plan is made of, as the bot and the Mini App write it: each group with a
// server in its mode, then the gifts.
func TestDescribeContents(t *testing.T) {
	o := Offer{
		Groups: []OfferGroup{{Name: "EU", Mode: domain.PoolMain}, {Name: "WL", Mode: domain.PoolOwn, Limit: 50 * domain.GiB},
			{Name: "TG", Mode: domain.PoolUnlimited}, {Name: "Premium", Mode: domain.PoolClosed}},
		Gifts: []OfferGift{{Package: db.TrafficPackage{Bytes: 20 * domain.GiB, Lifetime: domain.LifetimeUsed}, Pool: "WL"}},
	}
	got := model.DescribeContents(o.Model(), "ru")
	want := []string{"EU: входит", "WL: 50 ГБ отдельно", "TG: без лимита", "Premium: не входит", "В подарок: 20 ГБ · WL · пока не израсходован"}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: %q, want %q", i, got[i], want[i])
		}
	}
	if en := model.DescribeContents(o.Model(), "en"); en[1] != "WL: 50 GB of its own" || en[4] != "Gift: 20 GB · WL · until used up" {
		t.Fatalf("en: %q", en)
	}
	if len(model.DescribeContents(Offer{}.Model(), "ru")) != 0 {
		t.Fatal("a plan without groups or gifts says nothing more")
	}
}

// An offer says what its tariff is made of: each group a server of the tariff is in, in the
// tariff's mode of it, and each gift a payment will grant, with its group's name. A group no
// server is in, an archived package and one that adds to no quota of the tariff are left
// out; a tariff that gives no gift has none.
func TestOffersSayWhatTheTariffIsMadeOf(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := e.st.Q
	pool := func(name string, served bool) db.TrafficPool {
		t.Helper()
		p, err := q.CreateTrafficPool(ctx, db.CreateTrafficPoolParams{Name: name, CreatedAt: 1})
		must(t, err)
		if served {
			_, err = storetest.ServePool(ctx, q, p.ID)
			must(t, err)
		}
		return p
	}
	eu, wl := pool("EU", true), pool("WL", true)
	pool("Dark", false)
	must(t, q.AddTariffPool(ctx, db.AddTariffPoolParams{TariffID: e.sale.ID, PoolID: wl.ID, Mode: domain.PoolOwn,
		TrafficLimit: sql.NullInt64{Int64: 50 * domain.GiB, Valid: true}}))
	pk := domain.NewPackages(e.st, func() time.Time { return e.now })
	gift := func(name string, poolID int64) db.TrafficPackage {
		t.Helper()
		p, err := pk.Create(ctx, domain.PackageInput{Name: name, Bytes: domain.GiB, PoolID: poolID, Lifetime: domain.LifetimeUsed})
		must(t, err)
		return p
	}
	mainGift, wlGift, euGift, oldGift := gift("main", 0), gift("wl", wl.ID), gift("eu", eu.ID), gift("old", 0)
	must(t, pk.Archive(ctx, oldGift.ID))
	for _, p := range []db.TrafficPackage{mainGift, wlGift, euGift, oldGift} {
		must(t, q.AddTariffGift(ctx, db.AddTariffGiftParams{TariffID: e.sale.ID, PackageID: p.ID}))
	}
	plain, err := q.CreateTariff(ctx, db.CreateTariffParams{Name: "plain", DurationDays: 30, ResetStrategy: "none",
		PriceStars: sql.NullInt64{Int64: 10, Valid: true}, OnSale: 1, Sort: 9, CreatedAt: e.now.Unix()})
	must(t, err)

	offers, _, err := e.s.Offers(ctx)
	must(t, err)
	got := map[int64]Offer{}
	for _, o := range offers {
		got[o.Tariff.ID] = o
	}
	sale := got[e.sale.ID]
	if want := []OfferGroup{{Name: "EU", Mode: domain.PoolMain}, {Name: "WL", Mode: domain.PoolOwn, Limit: 50 * domain.GiB}}; !slices.Equal(sale.Groups, want) {
		t.Fatalf("the sale tariff's groups: %+v", sale.Groups)
	}
	if len(sale.Gifts) != 2 || sale.Gifts[0].Package.ID != mainGift.ID || sale.Gifts[0].Pool != "" ||
		sale.Gifts[1].Package.ID != wlGift.ID || sale.Gifts[1].Pool != "WL" {
		t.Fatalf("the sale tariff's gifts: %+v", sale.Gifts)
	}
	other, ok := got[plain.ID]
	if want := []OfferGroup{{Name: "EU", Mode: domain.PoolMain}, {Name: "WL", Mode: domain.PoolMain}}; !ok || !slices.Equal(other.Groups, want) || other.Gifts != nil {
		t.Fatalf("a tariff without gifts: %+v", other)
	}
}
