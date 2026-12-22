package egress

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Row is a row of the journal (§6.9): what one installation did with one host, port and result
// in one hour. It has no path and no query of a request, whose bytes the proxy never sees.
type Row struct {
	IID string `json:"iid"`
	// Hour is the UTC hour, by the unix seconds it starts at.
	Hour int64 `json:"hour"`
	// Host is Verdict.Host, or for a row of many hosts a mask or JournalOther (Folded).
	Host string `json:"host"`
	// Mask is Verdict.Mask: where the row goes once the hour has too many hosts.
	Mask string `json:"mask,omitempty"`
	// Port is the port; 0 in a row of JournalOther.
	Port int `json:"port"`
	// Result is CodeOK or why the connection was refused or broken.
	Result Code `json:"result"`
	// Conns counts the connections, Up and Down the bytes from the addon and to it.
	Conns int64 `json:"conns"`
	Up    int64 `json:"up"`
	Down  int64 `json:"down"`
}

type rowKey struct {
	iid    string
	hour   int64
	host   string
	port   int
	result Code
}

func (r Row) key() rowKey { return rowKey{r.IID, r.Hour, r.Host, r.Port, r.Result} }

// Folded is the row its counts go to when the hour has JournalHostsPerHour hosts already: the
// mask that let the host through, else JournalOther. The port stays with a mask, whose rule
// bounds the ports, and goes with JournalOther: an addon asks for any it likes, and each would
// be a row of its own.
func (r Row) Folded() Row {
	if r.Mask != "" {
		r.Host = r.Mask
	} else {
		r.Host, r.Port = JournalOther, 0
	}
	return r
}

// plus is r with the counts of o; no sum goes over maxBytes.
func (r Row) plus(o Row) Row {
	r.Conns, r.Up, r.Down = capped(r.Conns, o.Conns), capped(r.Up, o.Up), capped(r.Down, o.Down)
	return r
}

// Listed says whether the installation's list has Host by its exact name, as far as the row itself
// shows: the request came past Policy.Allow, or was broken off once it had carried something. There
// are no more hosts and ports of these than the list has, whatever names an addon makes up, and
// such a row is never folded: how a connection ends is up to the addon and the host, and what went
// there is to be seen.
func (r Row) Listed() bool {
	if r.Mask != "" {
		return false
	}
	switch r.Result {
	case CodeMethod, CodeSource, CodeLimit, CodeBudget, CodeHost, CodePort:
		return r.Up+r.Down > 0
	}
	return true
}

func capped(a, b int64) int64 { return min(a+b, maxBytes) }

const (
	// spoolExt ends a finished file, partExt one that is being written: it becomes the other by
	// a rename, so the panel never reads half of one.
	spoolExt = ".jsonl"
	partExt  = ".part"
	// spoolMode: the panel reads the files under a user of its own, and the directory is closed
	// to everybody but the two.
	spoolMode = 0o644
	// spoolFileMax bounds a file. A longer spool goes to several.
	spoolFileMax = 1 << 20
	// spoolMaxFiles and spoolMaxBytes bound the spool while the panel does not take it: at a
	// flush every five seconds more than an hour, and three quarters of the volume's 64 MiB.
	spoolMaxFiles = 1024
	spoolMaxBytes = 48 << 20
	// journalMaxRows bounds the rows that wait in memory for room in the spool.
	journalMaxRows = 1 << 15
)

// ErrSpoolFull is a Flush that found no room: the panel does not take the files. It is worth one
// line of the log, not one a flush.
var ErrSpoolFull = errors.New("the spool is full: the panel does not take its files")

// Journal sums up what went out and brings it to the panel by the spool, together with the
// readings of the Meter. Whatever an addon does, it takes a bounded room: refusals are counts of
// a row, past JournalHostsPerHour rows between two flushes those of one installation are folded
// (share), and once the spool and the memory are full, records are lost and their number goes with the
// next file.
type Journal struct {
	dir     string
	process string // tells the files of one process from another's
	// The limits, of the package's constants but in the tests.
	maxFiles, maxRows int
	maxBytes          int64

	flushing sync.Mutex // one Flush at a time; it guards files
	files    int

	mu       sync.Mutex // guards what waits for the next file
	rows     map[rowKey]Row
	perIID   map[string]share
	readings map[meterKey]int64
	closed   map[ClosedName]bool
	lost     int64
}

// NewJournal writes to dir, a directory that is there, and clears away the unfinished files a
// process before it left.
func NewJournal(dir string) (*Journal, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), partExt) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return nil, err
		}
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	j := &Journal{dir: dir, process: hex.EncodeToString(id), maxFiles: spoolMaxFiles, maxRows: journalMaxRows, maxBytes: spoolMaxBytes}
	j.clear()
	return j, nil
}

// clear empties what waits; j.mu is held.
func (j *Journal) clear() {
	j.rows, j.perIID, j.readings = map[rowKey]Row{}, map[string]share{}, map[meterKey]int64{}
	j.closed, j.lost = map[ClosedName]bool{}, 0
}

// share is how many rows of an installation wait, and how many of them are of requests that did not
// go through and may be for names of its own making.
type share struct{ rows, failed int }

func (s share) with(r Row) share {
	s.rows++
	if r.Result != CodeOK && !r.Listed() {
		s.failed++
	}
	return s
}

// has says whether there is room for one more row such as r. What did not go through keeps to half
// of the rows, as an addon makes up any names it likes for that. A host the list has by its exact
// name always has room (Row.Listed).
func (s share) has(r Row) bool {
	switch {
	case r.Listed():
		return true
	case r.Result != CodeOK && s.failed >= JournalHostsPerHour/2:
		return false
	}
	return s.rows < JournalHostsPerHour
}

// Add writes r down in the hour of now. A row without a host, a request for what is no name, goes
// to JournalOther. A request refused with CodeSource is nobody's and has no row.
func (j *Journal) Add(r Row, now time.Time) {
	r.Hour = window(now, hourSeconds)
	if r.Host == "" {
		r = r.Folded()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sum(r)
}

// sum adds r to the row it belongs to; j.mu is held.
func (j *Journal) sum(r Row) {
	_, there := j.rows[r.key()]
	if !there && !j.perIID[r.IID].has(r) {
		r = r.Folded()
		_, there = j.rows[r.key()]
	}
	switch k := r.key(); {
	case there:
		j.rows[k] = j.rows[k].plus(r)
	case len(j.rows) >= j.maxRows:
		j.lost++
	default:
		j.rows[k] = r
		j.perIID[r.IID] = j.perIID[r.IID].with(r)
	}
}

// Flush brings what was written down since the last one, and the readings, to the spool. On an
// error, a full spool among them, nothing of it is lost: it waits for the next Flush.
func (j *Journal) Flush(readings []Reading, now time.Time) error {
	j.flushing.Lock()
	defer j.flushing.Unlock()
	lines := j.take(readings)
	for len(lines) > 0 {
		n, err := j.writeFile(lines, now)
		if err != nil {
			j.putBack(lines)
			return fmt.Errorf("egress: spool %s: %w", j.dir, err)
		}
		lines = lines[n:]
	}
	return nil
}

// Close writes down a name that led to a hidden address (Names), for the panel to tell the admin. An
// installation has no more of those in a day than its list has hosts.
func (j *Journal) Close(c ClosedName) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed[c] = true
}

// spoolLine is a line of a file: one of the four.
type spoolLine struct {
	Log   *Row     `json:"log,omitempty"`
	Meter *Reading `json:"meter,omitempty"`
	// Closed is a name of Names' (NamesOptions.Closed).
	Closed *ClosedName `json:"closed,omitempty"`
	Lost   int64       `json:"lost,omitempty"`
}

// take empties what waits, the readings with it, and gives it as lines in a fixed order. The
// tunnels wait for the first alone, not for the sorting.
func (j *Journal) take(readings []Reading) []spoolLine {
	j.mu.Lock()
	j.keep(readings)
	rows, counts, closed, lost := j.rows, j.readings, j.closed, j.lost
	j.clear()
	j.mu.Unlock()

	lines := make([]spoolLine, 0, len(rows)+len(counts)+len(closed)+1)
	if lost > 0 {
		lines = append(lines, spoolLine{Lost: lost})
	}
	for _, c := range slices.SortedFunc(maps.Keys(closed), compareClosedNames) {
		lines = append(lines, spoolLine{Closed: &c})
	}
	for _, k := range slices.SortedFunc(maps.Keys(counts), compareMeterKeys) {
		lines = append(lines, spoolLine{Meter: &Reading{IID: k.iid, Day: k.day, Bytes: counts[k]}})
	}
	for _, k := range slices.SortedFunc(maps.Keys(rows), compareRowKeys) {
		r := rows[k]
		lines = append(lines, spoolLine{Log: &r})
	}
	return lines
}

// keep holds the highest reading of each day; j.mu is held.
func (j *Journal) keep(readings []Reading) {
	for _, r := range readings {
		k := meterKey{r.IID, r.Day}
		j.readings[k] = max(j.readings[k], r.Bytes)
	}
}

// putBack returns lines that were not written to what waits.
func (j *Journal) putBack(lines []spoolLine) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, l := range lines {
		switch {
		case l.Log != nil:
			j.sum(*l.Log)
		case l.Meter != nil:
			j.keep([]Reading{*l.Meter})
		case l.Closed != nil:
			j.closed[*l.Closed] = true
		default:
			j.lost += l.Lost
		}
	}
}

func compareClosedNames(a, b ClosedName) int {
	return cmp.Or(strings.Compare(a.IID, b.IID), strings.Compare(a.Host, b.Host))
}

func compareRowKeys(a, b rowKey) int {
	return cmp.Or(strings.Compare(a.iid, b.iid), cmp.Compare(a.hour, b.hour), strings.Compare(a.host, b.host),
		cmp.Compare(a.port, b.port), strings.Compare(string(a.result), string(b.result)))
}

// writeFile writes as many of the lines as a file takes and says how many those were.
func (j *Journal) writeFile(lines []spoolLine, now time.Time) (int, error) {
	var file bytes.Buffer
	n := 0
	for ; n < len(lines); n++ {
		raw, err := json.Marshal(lines[n])
		if err != nil {
			return 0, err
		}
		if n > 0 && file.Len()+len(raw)+1 > spoolFileMax {
			break
		}
		file.Write(raw)
		file.WriteByte('\n')
	}
	if err := j.room(int64(file.Len())); err != nil {
		return 0, err
	}
	name := spoolName(now, j.process, j.files)
	part := filepath.Join(j.dir, name+partExt)
	if err := os.WriteFile(part, file.Bytes(), spoolMode); err != nil { //nolint:gosec // G306: see spoolMode
		return 0, errors.Join(err, removeIfThere(part))
	}
	if err := os.Rename(part, filepath.Join(j.dir, name+spoolExt)); err != nil {
		return 0, errors.Join(err, removeIfThere(part))
	}
	j.files++
	return n, nil
}

// room says whether the spool takes one more file of size bytes.
func (j *Journal) room(size int64) error {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return err
	}
	if len(entries) >= j.maxFiles {
		return ErrSpoolFull
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // the panel has just taken it
		}
		if err != nil {
			return err
		}
		size += info.Size()
	}
	if size > j.maxBytes {
		return ErrSpoolFull
	}
	return nil
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// spoolName is the name of the nth file of a process without its ending. Names sort by time, and
// no two files ever have the same: the panel tells a file it has already taken in by its name.
func spoolName(at time.Time, process string, n int) string {
	return fmt.Sprintf("%013d-%s-%08d", at.UnixMilli(), process, n)
}
