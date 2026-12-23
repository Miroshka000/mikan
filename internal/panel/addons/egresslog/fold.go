package egresslog

import (
	"mikan/internal/egress"
	"mikan/internal/panel/store/db"
)

const (
	// hourRows is how many rows of names an hour of an installation has.
	hourRows = egress.JournalHostsPerHour
	// countMax bounds each count, as the spool's reader does: no sum of two leaves BIGINT.
	countMax = 1 << 50
)

// entry is a row of the journal on its way into the database.
type entry struct {
	egress.Row
	withSecret int64 // how many of Conns carried a secret
}

// add sums o up in e.
func (e *entry) add(o entry) {
	e.Conns, e.Up, e.Down = min(e.Conns+o.Conns, countMax), min(e.Up+o.Up, countMax), min(e.Down+o.Down, countMax)
	e.withSecret = min(e.withSecret+o.withSecret, countMax)
}

// hourKey is an hour of an installation, rowKey a row of it among those of one kind.
type hourKey struct {
	iid  string
	hour int64
}

type rowKey struct {
	hourKey
	host   string
	port   int
	result egress.Code
}

func (e entry) hourKey() hourKey { return hourKey{e.IID, e.Hour} }
func (e entry) key() rowKey      { return rowKey{e.hourKey(), e.Host, e.Port, e.Result} }

// fold gives rows as the journal keeps them, no two of one key. seen is what it has already, an answer
// for each of rows (LookUpAddonEgressHours). What went through takes its place first.
func fold(rows []entry, seen []db.LookUpAddonEgressHoursRow) []entry {
	f := folder{hours: map[hourKey]*room{}, placed: map[rowKey]int{}}
	for _, through := range []bool{true, false} {
		for i, e := range rows {
			if (e.Result == egress.CodeOK) == through {
				f.put(e, seen[i])
			}
		}
	}
	return f.rows
}

type folder struct {
	rows   []entry
	placed map[rowKey]int
	hours  map[hourKey]*room
}

// put adds e to the row it goes to, one the journal has or a new one, which its hour then counts.
func (f *folder) put(e entry, seen db.LookUpAddonEgressHoursRow) {
	h := f.hours[e.hourKey()]
	if h == nil {
		h = &room{rows: seen.Rows, failed: seen.Failed}
		f.hours[e.hourKey()] = h
	}
	if _, here := f.placed[e.key()]; !here && !seen.There {
		e.Row = h.place(e.Row)
	}
	if at, here := f.placed[e.key()]; here {
		f.rows[at].add(e)
		return
	}
	f.placed[e.key()] = len(f.rows)
	f.rows = append(f.rows, e)
	if !seen.There {
		h.add(e.Result)
	}
}

// room is how many rows an hour has, and how many of them did not go through.
type room struct{ rows, failed int64 }

func (h *room) add(result egress.Code) {
	h.rows++
	if result != egress.CodeOK {
		h.failed++
	}
}

// place is the row r goes to, which the hour does not have yet: its own while there is room, else the
// one Row.Folded names. A host the list has by its exact name (egress.Row.Listed) has a row of its own
// past the room as well, however its connections end: that is up to the addon, and what went there is to
// be seen. That it is on the list is the proxy's word, as the masks and the names are, so past as many
// rows again all go to other.
func (h *room) place(r egress.Row) egress.Row {
	switch {
	case h.rows >= 2*hourRows:
		r.Mask = ""
	case r.Listed(), h.rows < hourRows && (r.Result == egress.CodeOK || h.failed < hourRows/2):
		return r
	}
	return r.Folded()
}
