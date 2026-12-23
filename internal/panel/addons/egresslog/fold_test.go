package egresslog

import (
	"fmt"
	"slices"
	"testing"

	"mikan/internal/egress"
	"mikan/internal/panel/store/db"
)

// rowOf is a row of crm at port 443 with one connection, which carried a byte unless its host was refused.
func rowOf(host, mask string, result egress.Code) entry {
	e := entry{Row: egress.Row{IID: "crm", Hour: hour, Host: host, Mask: mask, Port: 443, Result: result, Conns: 1, Up: 1}}
	if result == egress.CodeHost {
		e.Up = 0
	}
	return e
}

// names are n rows with names of their own: h0, h1, ….
func names(n int, mask string, result egress.Code) []entry {
	rows := make([]entry, n)
	for i := range rows {
		rows[i] = rowOf(fmt.Sprintf("h%d.example.com", i), mask, result)
	}
	return rows
}

// seenAs is an answer about each of rows: the hour has so many rows, so many of them failed, and none
// of these.
func seenAs(rows []entry, have, failed int64) []db.LookUpAddonEgressHoursRow {
	seen := make([]db.LookUpAddonEgressHoursRow, len(rows))
	for i := range seen {
		seen[i] = db.LookUpAddonEgressHoursRow{Rows: have, Failed: failed}
	}
	return seen
}

// found tells how many rows came out, and the connections of host with result.
func found(rows []entry, host string, result egress.Code) (n int, conns int64) {
	for _, r := range rows {
		if r.Host == host && r.Result == result {
			conns += r.Conns
		}
	}
	return len(rows), conns
}

// An hour has 256 rows of names. What comes past them goes to the mask that let it through; a host of
// the list by its exact name and a row the journal has already stay themselves however full the hour is.
func TestFoldPastTheHoursRows(t *testing.T) {
	rows := append(names(3, "*.example.com", egress.CodeOK), rowOf("api.acme.dev", "", egress.CodeOK), rowOf("mail.acme.dev", "", egress.CodeOK))
	seen := seenAs(rows, hourRows-1, 0)
	seen[4].There = true
	got := fold(rows, seen)
	want := []entry{
		rowOf("h0.example.com", "*.example.com", egress.CodeOK),
		{Row: egress.Row{IID: "crm", Hour: hour, Host: "*.example.com", Mask: "*.example.com", Port: 443, Result: egress.CodeOK, Conns: 2, Up: 2}},
		rowOf("api.acme.dev", "", egress.CodeOK),
		rowOf("mail.acme.dev", "", egress.CodeOK),
	}
	if !slices.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
}

// What did not go through has half of the hour's rows and no more, and comes after what did: names an
// addon makes up push nothing it did send out of the journal.
func TestFoldKeepsRoomForWhatWentThrough(t *testing.T) {
	refused := names(10_000, "", egress.CodeHost)
	sent := names(20, "", egress.CodeOK)
	got := fold(slices.Concat(refused, sent), seenAs(slices.Concat(refused, sent), 0, 0))
	if n, other := found(got, egress.JournalOther, egress.CodeHost); n != 20+hourRows/2+1 || other != int64(len(refused)-hourRows/2) {
		t.Errorf("%d rows, %d connections of other", n, other)
	}
	for _, r := range sent {
		if _, conns := found(got, r.Host, egress.CodeOK); conns != 1 {
			t.Errorf("%s: %d connections", r.Host, conns)
		}
	}
	// The last places of an hour are for what went through, wherever it stands in the file.
	last := []entry{refused[0], refused[1], sent[0], sent[1]}
	other := entry{Row: egress.Row{IID: "crm", Hour: hour, Host: egress.JournalOther, Result: egress.CodeHost, Conns: 2}}
	if got, want := fold(last, seenAs(last, hourRows-2, 0)), []entry{sent[0], sent[1], other}; !slices.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	// In an hour that has its half of them, one more goes to other and what went through does not.
	got = fold([]entry{refused[0], sent[0]}, seenAs(sent[:2], hourRows/2, hourRows/2))
	if want := []entry{sent[0], {Row: egress.Row{IID: "crm", Hour: hour, Host: egress.JournalOther, Result: egress.CodeHost, Conns: 1}}}; !slices.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
}

// How a connection to a host of the list ends is up to the addon: whatever it makes of it, the host has
// its row in a full hour. That it is on the list is the proxy's word, so there is an end to these too.
func TestFoldKeepsTheHostsOfTheList(t *testing.T) {
	cut := rowOf("api.acme.dev", "", egress.CodeBudget) // it had carried something by then
	refused := cut
	refused.Host, refused.Up = "made.up.example", 0
	rows := []entry{cut, rowOf("mail.acme.dev", "", egress.CodeTimeout), refused}
	other := entry{Row: egress.Row{IID: "crm", Hour: hour, Host: egress.JournalOther, Result: egress.CodeBudget, Conns: 1}}
	if got, want := fold(rows, seenAs(rows, hourRows, hourRows/2)), []entry{rows[0], rows[1], other}; !slices.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	var many []entry
	for i := range 10_000 {
		many = append(many, rowOf(fmt.Sprintf("m%d.example", i), "", egress.CodeTimeout))
	}
	if n, conns := found(fold(many, seenAs(many, 0, 0)), egress.JournalOther, egress.CodeTimeout); n != 2*hourRows+1 || conns != int64(len(many)-2*hourRows) {
		t.Errorf("%d rows, %d connections of other", n, conns)
	}
}

// The masks are the proxy's word as well: past as many rows again they go to other too, so an hour is
// bounded whatever comes.
func TestFoldBoundsTheMasks(t *testing.T) {
	var rows []entry
	for i := range 10_000 {
		rows = append(rows, rowOf(fmt.Sprintf("a.m%d.example", i), fmt.Sprintf("*.m%d.example", i), egress.CodeOK))
	}
	got := fold(rows, seenAs(rows, 0, 0))
	if n, other := found(got, egress.JournalOther, egress.CodeOK); n != 2*hourRows+1 || other != int64(len(rows)-2*hourRows) {
		t.Errorf("%d rows, %d connections of other", n, other)
	}
}

// Each hour of each installation has a room of its own, and rows of one key come out as one.
func TestFoldByInstallationAndHour(t *testing.T) {
	shop, later := rowOf("a.acme.dev", "", egress.CodeOK), rowOf("a.acme.dev", "", egress.CodeOK)
	shop.IID, later.Hour = "shop", hour+3600
	rows := []entry{rowOf("a.acme.dev", "", egress.CodeOK), shop, later}
	seen := seenAs(rows, 0, 0)
	seen[0].Rows = 2 * hourRows
	got := fold(rows, seen)
	other := rowOf(egress.JournalOther, "", egress.CodeOK)
	other.Port = 0
	if want := []entry{other, shop, later}; !slices.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	// The proxy folds what it cannot hold itself: its row of the mask and those folded here are one.
	rows = append(names(2, "*.example.com", egress.CodeOK), rowOf("*.example.com", "*.example.com", egress.CodeOK))
	if got := fold(rows, seenAs(rows, hourRows, 0)); len(got) != 1 || got[0].Conns != 3 || got[0].Host != "*.example.com" {
		t.Errorf("%+v", got)
	}
}

// Sums stay within what the database takes, whatever a file says.
func TestFoldCapsTheSums(t *testing.T) {
	rows := names(10_000, "*.example.com", egress.CodeOK)
	for i := range rows {
		rows[i].Conns, rows[i].Up, rows[i].Down, rows[i].withSecret = countMax, countMax, countMax, countMax
	}
	for _, r := range fold(rows, seenAs(rows, 0, 0)) {
		if r.Conns != countMax || r.Up != countMax || r.Down != countMax || r.withSecret != countMax {
			t.Fatalf("%+v", r)
		}
	}
}
