package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
)

// tariffList is the tariffs on the list as GET /api/v1/tariffs gives them: their ids and their
// places, in its order.
func tariffList(t *testing.T, f *hostFixture) (ids, places []int64) {
	t.Helper()
	code, body := f.do(http.MethodGet, "/api/v1/tariffs", "")
	if code != http.StatusOK {
		t.Fatalf("the list: %d %s", code, body)
	}
	var list []TariffView
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		ids = append(ids, v.ID)
		places = append(places, v.Sort)
	}
	return ids, places
}

// saveTariff sends a tariff's body and gives the tariff as the answer has it.
func saveTariff(t *testing.T, f *hostFixture, method, path, body string, want int) TariffView {
	t.Helper()
	code, out := f.send(method, path, body)
	if code != want {
		t.Fatalf("%s %s: %d %s", method, path, code, out)
	}
	var v TariffView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// wantOrder fails the test unless the list is ids in this order, at the places 1, 2, ...
func wantOrder(t *testing.T, f *hostFixture, when string, ids ...int64) {
	t.Helper()
	places := make([]int64, len(ids))
	for i := range places {
		places[i] = int64(i + 1)
	}
	if got, at := tariffList(t, f); !slices.Equal(got, ids) || !slices.Equal(at, places) {
		t.Fatalf("%s: %v at %v, want %v at %v", when, got, at, ids, places)
	}
}

func tariffPath(id int64) string { return "/api/v1/tariffs/" + strconv.FormatInt(id, 10) }

// orderBody is the body of PUT /api/v1/tariffs/order.
func orderBody(ids ...int64) string {
	raw, _ := json.Marshal(map[string][]int64{"ids": ids})
	return string(raw)
}

// plainTariff is a tariff's body with only what a body needs, and more fields after a comma.
const plainTariff = `{"name":%q,"duration_days":30,"reset_strategy":"none"%s}`

// The tariffs go in the order of a list that names every tariff out of the archive once,
// numbered from 1; any other list is refused at body.ids, the tariff it trips on named, and
// moves nothing.
func TestOrderTariffs(t *testing.T) {
	f := newHostFixture(t, false)
	ids, _ := tariffList(t, f)
	if len(ids) != 3 {
		t.Fatalf("the seed's tariffs: %v", ids)
	}
	a, b, c := ids[0], ids[1], ids[2]
	old := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", fmt.Sprintf(plainTariff, "old", ""), http.StatusCreated).ID
	if code, body := f.send(http.MethodDelete, tariffPath(old), ""); code != http.StatusNoContent {
		t.Fatalf("archive: %d %s", code, body)
	}

	// Nobody, a session without the CSRF header and a key that only reads are refused before
	// anything moves.
	for _, who := range []struct {
		as     string
		status int
		code   string
	}{{"none", http.StatusUnauthorized, "unauthorized"}, {"nocsrf", http.StatusForbidden, "csrf"}, {"read", http.StatusForbidden, "read_only_key"}} {
		if code, body := f.do(http.MethodPut, "/api/v1/tariffs/order", who.as); code != who.status || !strings.Contains(body, who.code) {
			t.Errorf("as %s: %d %s, want %d %s", who.as, code, body, who.status, who.code)
		}
	}
	wantOrder(t, f, "after the refused requests", a, b, c)

	// The path is the order's, not a tariff's with the id "order".
	if code, body := f.send(http.MethodPut, "/api/v1/tariffs/order", orderBody(c, a, b)); code != http.StatusNoContent {
		t.Fatalf("the order: %d %s", code, body)
	}
	wantOrder(t, f, "after the order", c, a, b)

	for _, tc := range []struct {
		name  string
		ids   []int64
		names int64 // the id the refusal carries; 0: none
	}{
		{"a tariff twice", []int64{b, a, a}, a},
		{"a tariff that is not there", []int64{b, a, c, 999_999}, 999_999},
		{"a tariff in the archive", []int64{b, a, c, old}, old},
		{"a tariff left out", []int64{b, a}, 0},
	} {
		code, body := f.send(http.MethodPut, "/api/v1/tariffs/order", orderBody(tc.ids...))
		var refusal struct {
			Errors []struct {
				Location string `json:"location"`
				Message  string `json:"message"`
				Value    *int64 `json:"value"`
			} `json:"errors"`
		}
		if err := json.Unmarshal([]byte(body), &refusal); err != nil {
			t.Fatalf("%s: %v %s", tc.name, err, body)
		}
		if code != http.StatusUnprocessableEntity || len(refusal.Errors) != 1 {
			t.Errorf("%s: %d %s, want one refused field", tc.name, code, body)
			continue
		}
		e := refusal.Errors[0]
		named := int64(0)
		if e.Value != nil {
			named = *e.Value
		}
		if e.Location != "body.ids" || e.Message != "tariff_order_mismatch" || named != tc.names {
			t.Errorf("%s: %s %s %d, want body.ids tariff_order_mismatch %d", tc.name, e.Location, e.Message, named, tc.names)
		}
	}
	wantOrder(t, f, "after the refused lists", c, a, b)

	rows, err := f.st.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, r := range rows {
		if r.Action == "tariff.order" && r.TargetType.String == "tariff" {
			details = append(details, r.Details.String)
		}
	}
	if want := fmt.Sprintf(`{"ids":[%d,%d,%d]}`, c, a, b); !slices.Equal(details, []string{want}) {
		t.Fatalf("the journal: %q, want %q once", details, want)
	}
}

// A new tariff without a place goes last, and one saved without its place keeps it, the one
// an order gave it included; a place sent is the one the tariff takes.
func TestTariffPlaceOnSave(t *testing.T) {
	f := newHostFixture(t, false)
	seed, places := tariffList(t, f)
	if !slices.Equal(places, []int64{1, 2, 3}) {
		t.Fatalf("the seed's places: %v", places)
	}
	last := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", fmt.Sprintf(plainTariff, "last", ""), http.StatusCreated)
	if last.Sort != 4 {
		t.Fatalf("a new tariff without a place: at %d, want 4", last.Sort)
	}
	first := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", fmt.Sprintf(plainTariff, "first", `,"sort":0`), http.StatusCreated)
	if first.Sort != 0 {
		t.Fatalf("a new tariff at 0: at %d", first.Sort)
	}
	if got, _ := tariffList(t, f); !slices.Equal(got, []int64{first.ID, seed[0], seed[1], seed[2], last.ID}) {
		t.Fatalf("the list: %v", got)
	}

	if code, body := f.send(http.MethodPut, "/api/v1/tariffs/order", orderBody(last.ID, seed[2], seed[1], seed[0], first.ID)); code != http.StatusNoContent {
		t.Fatalf("the order: %d %s", code, body)
	}
	if kept := saveTariff(t, f, http.MethodPut, tariffPath(last.ID), fmt.Sprintf(plainTariff, "last, renamed", ""), http.StatusOK); kept.Sort != 1 {
		t.Fatalf("saved without its place: at %d, want the order's 1", kept.Sort)
	}
	if moved := saveTariff(t, f, http.MethodPut, tariffPath(last.ID), fmt.Sprintf(plainTariff, "last", `,"sort":9`), http.StatusOK); moved.Sort != 9 {
		t.Fatalf("saved with a place: at %d, want 9", moved.Sort)
	}

	// The archive holds no place on the list: a new tariff goes after the last one out of it
	// (first, at 5).
	if code, body := f.send(http.MethodDelete, tariffPath(last.ID), ""); code != http.StatusNoContent {
		t.Fatalf("archive: %d %s", code, body)
	}
	if next := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", fmt.Sprintf(plainTariff, "next", ""), http.StatusCreated); next.Sort != 6 {
		t.Fatalf("a new tariff after one went to the archive: at %d, want 6", next.Sort)
	}
	if code, body := f.send(http.MethodPut, tariffPath(999_999), fmt.Sprintf(plainTariff, "ghost", "")); code != http.StatusNotFound {
		t.Fatalf("a tariff that is not there, saved without a place: %d %s", code, body)
	}
}

// A save without a place reads the tariff's place and writes it back in one transaction
// (updateTariff through tariffSort). It holds the row meanwhile: an order saved then waits
// for it, and is not written over by the place the save read.
func TestTariffPlaceHeldWhileSaved(t *testing.T) {
	f := newHostFixture(t, false)
	ids, _ := tariffList(t, f)
	ctx := context.Background()
	read, release := make(chan struct{}), make(chan struct{})
	// The transaction's callback runs again on a conflict; a test that fails early still lets
	// the save end, so that its transaction does not hold the database.
	readOnce, free := sync.OnceFunc(func() { close(read) }), sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	saved := make(chan error, 1)
	go func() {
		saved <- f.deps.Store.TxRC(ctx, func(q *db.Queries) error {
			place, _, err := tariffSort(ctx, q, ids[0], nil)
			if err != nil {
				return err
			}
			readOnce()
			<-release
			return q.SetTariffSort(ctx, db.SetTariffSortParams{Sort: place, ID: ids[0]})
		})
	}()
	<-read
	type answer struct {
		code int
		body string
	}
	ordered := make(chan answer, 1)
	go func() {
		code, body := f.send(http.MethodPut, "/api/v1/tariffs/order", orderBody(ids[2], ids[1], ids[0]))
		ordered <- answer{code, body}
	}()
	select {
	case a := <-ordered:
		t.Fatalf("the order went through while a save held the tariff's place: %d %s", a.code, a.body)
	case <-time.After(300 * time.Millisecond):
	}
	free()
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if a := <-ordered; a.code != http.StatusNoContent {
		t.Fatalf("the order after the save: %d %s", a.code, a.body)
	}
	wantOrder(t, f, "the order saved after the save", ids[2], ids[1], ids[0])
}
