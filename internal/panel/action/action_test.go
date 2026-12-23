package action

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"testing"

	"mikan/internal/panel/addons/spec"
	addonspec "mikan/spec/addons"
)

func TestByNamesTheActorOfTheCall(t *testing.T) {
	ctx := context.Background()
	if by := By(ctx); by != Panel {
		t.Errorf("a context nobody marked acts as %q", by)
	}
	if by := By(With(ctx, Call{})); by != Panel {
		t.Errorf("a call without an actor acts as %q", by)
	}
	if by := By(With(ctx, Call{Actor: Admin})); by != Admin {
		t.Errorf("the admin's call acts as %q", by)
	}
	addon := With(ctx, Call{Actor: Addon, AddonIID: "i1", AddonRef: "acme/shop"})
	if By(addon) != Addon || AddonIID(addon) != "i1" || AddonRef(addon) != "acme/shop" {
		t.Errorf("the addon's call acts as %q, %q, %q", By(addon), AddonIID(addon), AddonRef(addon))
	}
	// A call made within another is its own: an addon's name does not go on with it.
	inner := With(addon, Call{Actor: Subscriber})
	if By(inner) != Subscriber || AddonIID(inner) != "" || AddonRef(inner) != "" {
		t.Errorf("the subscriber's call acts as %q, %q, %q", By(inner), AddonIID(inner), AddonRef(inner))
	}
}

// The admin's calls and the panel's own tasks have no ledger: the domain tells them all the same.
func TestTellingWithoutALedgerDoesNothing(t *testing.T) {
	for _, ctx := range []context.Context{context.Background(), With(context.Background(), Call{Actor: Admin})} {
		Spend(ctx, Days, 30)
		Checked(ctx)
		Created(ctx, "user", 7)
		Undone(ctx)
	}
}

func TestLedgerKeepsWhatTheActionTells(t *testing.T) {
	l := new(Ledger)
	ctx := With(context.Background(), Call{Actor: Addon, Ledger: l})
	if l.Reckoned() || len(l.Spent()) != 0 || len(l.Created()) != 0 || l.Undone() {
		t.Fatal("a new ledger holds something")
	}
	Spend(ctx, Bytes, 5)
	Spend(ctx, Days, 30)
	Spend(ctx, Bytes, 7)
	Created(ctx, "payment", 3)
	Created(ctx, "topup", 4)
	if want := (map[Budget]int64{Bytes: 12, Days: 30}); !maps.Equal(l.Spent(), want) || !l.Reckoned() {
		t.Errorf("spent %v, reckoned %v, want %v", l.Spent(), l.Reckoned(), want)
	}
	if want := []Object{{"payment", 3}, {"topup", 4}}; !slices.Equal(l.Created(), want) {
		t.Errorf("created %v, want %v", l.Created(), want)
	}
	// What the reader does with its copies is its own.
	l.Spent()[Bytes] = 0
	l.Created()[0].ID = 0
	if l.Spent()[Bytes] != 12 || l.Created()[0].ID != 3 {
		t.Error("the ledger changed under its reader")
	}
}

// A conflict runs the action again: told twice, it must count once.
func TestLedgerResetForgetsTheAttemptBefore(t *testing.T) {
	l := new(Ledger)
	ctx := With(context.Background(), Call{Actor: Addon, Ledger: l})
	for range 3 {
		l.Reset()
		if l.Reckoned() || len(l.Spent()) != 0 || len(l.Created()) != 0 {
			t.Fatal("the attempt before is still on the account")
		}
		Spend(ctx, Days, 10)
		Created(ctx, "user", 1)
	}
	if l.Spent()[Days] != 10 || len(l.Created()) != 1 {
		t.Errorf("three attempts of one action spent %v and created %v", l.Spent(), l.Created())
	}
}

func TestLedgerReckonsWithoutSpending(t *testing.T) {
	for name, tell := range map[string]func(context.Context){
		"checked":     Checked,
		"spends zero": func(ctx context.Context) { Spend(ctx, Bytes, 0) },
	} {
		l := new(Ledger)
		tell(With(context.Background(), Call{Actor: Addon, Ledger: l}))
		if !l.Reckoned() || l.Spent()[Bytes] != 0 {
			t.Errorf("%s: reckoned %v, spent %v", name, l.Reckoned(), l.Spent())
		}
	}
	// What an action made does not say its budget was reckoned.
	l := new(Ledger)
	Created(With(context.Background(), Call{Actor: Addon, Ledger: l}), "user", 1)
	if l.Reckoned() {
		t.Error("an object made passed for a budget reckoned")
	}
}

// An amount that wrapped around must not give units back: it spends more than any budget holds,
// and nothing told after it makes that less.
func TestLedgerTakesABrokenAmountForAll(t *testing.T) {
	for name, amounts := range map[string][]int64{
		"negative":           {-1},
		"negative after":     {10, -10},
		"positive after it":  {-1, 5},
		"past int64":         {math.MaxInt64, 1},
		"past int64 in two":  {math.MaxInt64/2 + 1, math.MaxInt64/2 + 1},
		"the least of int64": {math.MinInt64, 0},
	} {
		l := new(Ledger)
		ctx := With(context.Background(), Call{Actor: Addon, Ledger: l})
		for _, n := range amounts {
			Spend(ctx, Bytes, n)
		}
		if got := l.Spent()[Bytes]; got != math.MaxInt64 {
			t.Errorf("%s: %v spend %d, want all of int64", name, amounts, got)
		}
	}
	l := new(Ledger)
	ctx := With(context.Background(), Call{Actor: Addon, Ledger: l})
	Spend(ctx, Bytes, math.MaxInt64-1)
	Spend(ctx, Bytes, 1)
	Spend(ctx, Days, 1)
	if l.Spent()[Bytes] != math.MaxInt64 || l.Spent()[Days] != 1 {
		t.Errorf("the largest amount there is: %v", l.Spent())
	}
}

// An action is undone after its transaction committed: no attempt comes after that.
func TestLedgerKeepsThatTheActionWasUndone(t *testing.T) {
	l := new(Ledger)
	ctx := With(context.Background(), Call{Actor: Addon, Ledger: l})
	Created(ctx, "payment", 3)
	Undone(ctx)
	if !l.Undone() || len(l.Created()) != 1 {
		t.Errorf("undone %v, created %v", l.Undone(), l.Created())
	}
}

// The reckoner finds the scope's budget by the unit: a budget whose unit the contract does not
// count in a window would be spent by nobody.
func TestBudgetsAreUnitsOfTheContract(t *testing.T) {
	windowed := map[string]bool{}
	for _, b := range spec.Budgets {
		windowed[b.Unit] = windowed[b.Unit] || b.Window != "" && b.Kind == ""
	}
	for _, b := range []Budget{Days, Bytes, Switches, Subscriptions, Money} {
		if !windowed[string(b)] {
			t.Errorf("no windowed budget of budgets.yaml is counted in %q", b)
		}
	}
}

// The events write By as it is.
func TestActorsAreThoseOfTheEvents(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	updated, _ := c.Events.Events.Get("user.updated")
	by, _ := updated.Data.Fields.Get("by")
	var got []Actor
	for _, v := range by.Values {
		got = append(got, Actor(fmt.Sprint(v)))
	}
	slices.Sort(got)
	if want := []Actor{Addon, Admin, Panel, Subscriber}; !slices.Equal(got, want) {
		t.Errorf("user.updated is by %v, the actors are %v", got, want)
	}
}

// What a subscriber does through an addon is his own action, reckoned to the addon's call.
func TestAsKeepsTheCall(t *testing.T) {
	ledger := new(Ledger)
	ctx := As(With(context.Background(), Call{Actor: Addon, AddonIID: "subs", AddonRef: "acme/subs", Ledger: ledger}), Subscriber)
	Created(ctx, "payment", 7)
	if By(ctx) != Subscriber || AddonIID(ctx) != "subs" || AddonRef(ctx) != "" || len(ledger.Created()) != 1 {
		t.Errorf("by %s through %q of %q, the ledger has %v", By(ctx), AddonIID(ctx), AddonRef(ctx), ledger.Created())
	}
}
