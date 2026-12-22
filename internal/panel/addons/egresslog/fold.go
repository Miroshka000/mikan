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

// room is how many rows an hour has already, and how many of them did not go through.
type room struct{ rows, failed int64 }

// place is the row r goes to, which the hour does not have yet: its own while there is room, else the
// one Row.Folded names. The masks are the proxy's word as the names are, so past as many rows again
// they go to other as well.
func (h room) place(r egress.Row) egress.Row {
	if h.rows < hourRows && (r.Result == egress.CodeOK || h.failed < hourRows/2) {
		return r
	}
	if h.rows >= 2*hourRows {
		r.Mask = ""
	}
	return r.Folded()
}

// fold gives rows as the journal keeps them, no two of one key. seen is what it has already, an answer
// for each of rows (LookUpAddonEgressHours). What went through takes its place first.
func fold(rows []entry, seen []db.LookUpAddonEgressHoursRow) []entry {
	var out []entry
	hours, placed := map[hourKey]*room{}, map[rowKey]int{}
	put := func(e entry, seen db.LookUpAddonEgressHoursRow) {
		h := hours[e.hourKey()]
		if h == nil {
			h = &room{rows: seen.Rows, failed: seen.Failed}
			hours[e.hourKey()] = h
		}
		if _, here := placed[e.key()]; !here && !seen.There {
			e.Row = h.place(e.Row)
		}
		if at, here := placed[e.key()]; here {
			out[at].add(e)
			return
		}
		placed[e.key()] = len(out)
		out = append(out, e)
		if seen.There {
			return // the hour's count has it
		}
		h.rows++
		if e.Result != egress.CodeOK {
			h.failed++
		}
	}
	for _, through := range []bool{true, false} {
		for i, e := range rows {
			if (e.Result == egress.CodeOK) == through {
				put(e, seen[i])
			}
		}
	}
	return out
}
