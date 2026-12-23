package action

import (
	"maps"
	"math"
	"slices"
	"sync"
)

// Budget is what an action spends of an addon's budget by its outcome rather than by the
// call. The value is the unit of spec/addons/budgets.yaml: the budget itself is the one of the
// call's scope counted in it (days_per_day of users:grant in days).
type Budget string

const (
	Days          Budget = "days"
	Bytes         Budget = "bytes"
	Switches      Budget = "tariff_switches"
	Subscriptions Budget = "subscriptions"
	Money         Budget = "minor_currency"
)

// Object is an object an action made.
type Object struct {
	Kind string
	ID   int64
}

// Ledger is the account of one call: what the action told in the attempt of its transaction
// that runs now, and whether it was undone since. Whoever reckons the call resets it at the
// start of each attempt (store.Companion.Begin) and reads it at the end (Commit). A nil one
// takes everything and keeps nothing.
type Ledger struct {
	mu       sync.Mutex
	spent    map[Budget]int64
	reckoned bool
	created  []Object
	undone   bool
}

// Reset forgets what the attempt before told: it rolled back.
func (l *Ledger) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spent, l.reckoned, l.created = nil, false, nil
}

// Spent is how much the action spends by budget.
func (l *Ledger) Spent() map[Budget]int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return maps.Clone(l.spent)
}

// Reckoned: the action told what it spends, or that it spends nothing (Checked).
func (l *Ledger) Reckoned() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reckoned
}

// Created are the objects the action made, in order.
func (l *Ledger) Created() []Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.created)
}

// Undone: the action was taken back after it committed.
func (l *Ledger) Undone() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.undone
}

// spend adds amount to b. A negative amount, or a sum past int64, is an arithmetic gone wrong
// in the caller: it takes the whole range, which no budget holds, rather than give units back.
func (l *Ledger) spend(b Budget, amount int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reckoned = true
	if l.spent == nil {
		l.spent = map[Budget]int64{}
	}
	if amount < 0 || l.spent[b] > math.MaxInt64-amount {
		l.spent[b] = math.MaxInt64
		return
	}
	l.spent[b] += amount
}

func (l *Ledger) check() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reckoned = true
}

func (l *Ledger) create(o Object) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.created = append(l.created, o)
}

func (l *Ledger) undo() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.undone = true
}
