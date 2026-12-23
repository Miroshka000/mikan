package egresslog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/storetest"
)

// What the proxy wrote down comes into the journal and the budgets, and its file goes. The same file
// met again, as by a panel that stopped before it removed it, adds nothing; the next file adds to
// the rows and raises the odometer.
func TestRoundCountsAFileOnce(t *testing.T) {
	w := newWorld(t, "crm", "shop")
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 2, Up: 10, Down: 100}, w.now)
	w.proxy.Add(egress.Row{IID: "crm", Host: "n1.example.net", Port: 8443, Result: egress.CodeHost, Conns: 3}, w.now)
	w.proxy.Add(egress.Row{IID: "shop", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 1, Down: 2}, w.now)
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 110}, egress.Reading{IID: "shop", Day: egress.Day(w.now), Bytes: 3})
	name := w.files()[0]
	raw := w.read(name)

	for _, met := range []string{"first", "again"} {
		w.write(name, raw)
		if got := w.ingest(); got != (taken{files: 1}) {
			t.Errorf("%s: %+v", met, got)
		}
		w.wantJournal("crm 0 api.acme.dev:443 proxy ok 2 10 100 0", "crm 0 n1.example.net:8443 proxy host 3 0 0 0", "shop 0 api.acme.dev:443 proxy ok 1 1 2 0")
		w.wantUsed("crm 0 egress 110", "shop 0 egress 3")
		w.wantFiles()
	}

	w.now = noon.Add(time.Hour)
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Up: 5, Down: 50}, noon.Add(59*time.Minute))
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 7, Down: 70}, w.now)
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 242})
	w.ingest()
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 2 15 150 0", "crm 0 n1.example.net:8443 proxy host 3 0 0 0",
		"crm 1 api.acme.dev:443 proxy ok 1 7 70 0", "shop 0 api.acme.dev:443 proxy ok 1 1 2 0")
	w.wantUsed("crm 0 egress 242", "shop 0 egress 3")
}

// A reading that comes late, after a higher one of its day, lowers nothing, and one of another day
// has a row of its own.
func TestRoundKeepsTheHighestReading(t *testing.T) {
	w := newWorld(t, "crm")
	yesterday := egress.Day(noon) - 86400
	for _, r := range []egress.Reading{{IID: "crm", Day: egress.Day(noon), Bytes: 500}, {IID: "crm", Day: egress.Day(noon), Bytes: 400}, {IID: "crm", Day: yesterday, Bytes: 7}} {
		w.flush(r)
		w.ingest()
	}
	w.wantUsed("crm -1 egress 7", "crm 0 egress 500")
}

// The proxy reads what addons send, so nothing is taken on its word: a line that is not the journal's
// is counted and passed over, and so is one of an installation there is none of, its reading as well.
// The rest of the file comes in.
func TestRoundPassesOverWhatIsNotOurs(t *testing.T) {
	w := newWorld(t, "crm")
	row := fmt.Sprintf(`{"log":{"iid":"crm","hour":%d,"host":"api.acme.dev","port":443,"result":"ok","conns":1,"up":2,"down":3}}`, hour)
	reading := fmt.Sprintf(`{"meter":{"iid":"crm","day":%d,"bytes":5}}`, egress.Day(noon))
	stranger := strings.NewReplacer("crm", "gone")
	w.put(1, strings.Join([]string{"", `{"log":{"iid":"crm"`, stranger.Replace(row), row, strings.Replace(row, `"port":443`, `"port":-1`, 1),
		stranger.Replace(reading), reading, `{"lost":4}`}, "\n")+"\n")
	if got := w.ingest(); got != (taken{files: 1, bad: 3, unknown: 2, lost: 4}) {
		t.Errorf("%+v", got)
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 1 2 3 0")
	w.wantUsed("crm 0 egress 5")
	w.wantFiles()
}

// A file the proxy is still writing is let be, and so is whatever else lies in the spool.
func TestRoundTakesFinishedFilesAlone(t *testing.T) {
	w := newWorld(t, "crm")
	part := strings.TrimSuffix(w.put(1, ""), ".jsonl") + ".jsonl.part"
	w.ingest()
	w.write(part, []byte(`{"lost":1}`+"\n"))
	w.write("notes.txt", []byte("x"))
	if got := w.ingest(); got != (taken{}) {
		t.Errorf("%+v", got)
	}
	w.wantFiles(part, "notes.txt")
}

// A file that cannot be read is removed and counted, or it would lie there for good; the others
// come in.
func TestRoundRemovesAFileItCannotRead(t *testing.T) {
	w := newWorld(t, "crm")
	broken := w.put(1, "")
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
	w.flush()
	read, unreadable := w.in.read, errors.New("input/output error")
	w.in.read = func(dir, name string, now time.Time) (egress.Batch, error) {
		if name == broken {
			return egress.Batch{}, unreadable
		}
		return read(dir, name, now)
	}
	if got, err := w.in.round(context.Background()); got != (taken{files: 1, unread: 1}) || !errors.Is(err, unreadable) {
		t.Errorf("%+v %v", got, err)
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 1 0 0 0")
	w.wantFiles()
}

// The server may be out of descriptors for a while: a file is not lost by that.
func TestRoundKeepsAFileItCannotReadNow(t *testing.T) {
	w := newWorld(t, "crm")
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
	w.flush()
	files, read := w.files(), w.in.read
	w.in.read = func(string, string, time.Time) (egress.Batch, error) {
		return egress.Batch{}, &fs.PathError{Op: "openat", Path: "x", Err: syscall.EMFILE}
	}
	if got, err := w.in.round(context.Background()); got != (taken{}) || !errors.Is(err, syscall.EMFILE) {
		t.Errorf("%+v %v", got, err)
	}
	w.wantFiles(files...)
	w.in.read = read
	if got, err := w.in.round(context.Background()); err != nil || got != (taken{files: 1}) {
		t.Errorf("%+v %v", got, err)
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 1 0 0 0")
}

// A file whose transaction fails stays whole for the next round: nothing of it is in, its name
// neither. The files after it wait too, as the database is what failed.
func TestRoundAgainAfterTheDatabaseFails(t *testing.T) {
	w := newWorld(t, "crm")
	for range 2 {
		w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
		w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 9})
	}
	files := w.files()
	down := errors.New("the database is down")
	failing := true
	faulty, err := storetest.WithFault(context.Background(), w.st, func(query string) error {
		if failing && strings.HasPrefix(query, "-- name: RaiseAddonEgressMeters ") {
			return down
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	in := NewIngester(NewStore(faulty, w.log.now), w.spool, w.in.log)
	if got, err := in.round(context.Background()); !errors.Is(err, down) || got != (taken{}) {
		t.Fatalf("%+v %v", got, err)
	}
	w.wantJournal()
	w.wantFiles(files...)

	failing = false
	if got, err := in.round(context.Background()); err != nil || got != (taken{files: 2}) {
		t.Fatalf("%+v %v", got, err)
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 2 0 0 0")
	w.wantUsed("crm 0 egress 9")
	w.wantFiles()
}

// A file that cannot be removed counts once however long it lies there: the sweep forgets the names
// of files after a day, and never this one's. It holds up none of the others.
func TestRoundCountsAFileThatStaysOnce(t *testing.T) {
	w := newWorld(t, "crm")
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
	w.flush()
	stuck, readOnly := w.files()[0], errors.New("read-only file system")
	w.in.remove = func(path string) error {
		if filepath.Base(path) == stuck {
			return readOnly
		}
		return os.Remove(path)
	}
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 10}, w.now)
	w.flush()
	for round := range 8 {
		if _, err := w.in.round(context.Background()); !errors.Is(err, readOnly) {
			t.Fatalf("round %d: %v", round, err)
		}
		w.now = w.now.Add(10 * time.Hour)
		if err := v3store.Sweep(context.Background(), w.st.Q, w.now); err != nil {
			t.Fatal(err)
		}
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 11 0 0 0")
	w.wantFiles(stuck)
}

// A backlog goes over some rounds, the oldest file first, whatever a proxy piles up.
func TestRoundTakesABoundedNumberOfFiles(t *testing.T) {
	w := newWorld(t, "crm")
	for n := range filesPerRound + 3 {
		w.put(n, fmt.Sprintf(`{"log":{"iid":"crm","hour":%d,"host":"h%03d.acme.dev","port":443,"result":"ok","conns":1,"up":0,"down":0}}`+"\n", hour, n))
	}
	if got := w.ingest(); got != (taken{files: filesPerRound}) {
		t.Errorf("the first round: %+v", got)
	}
	if left := w.files(); len(left) != 3 || !strings.HasSuffix(left[0], fmt.Sprintf("-%08d.jsonl", filesPerRound)) {
		t.Errorf("it leaves %q", left)
	}
	if got := w.ingest(); got != (taken{files: 3}) {
		t.Errorf("the second round: %+v", got)
	}
}

// A file is one insert into the journal and one into the budgets, whatever it holds.
func TestRoundWritesAFileInOneInsert(t *testing.T) {
	w := newWorld(t, "crm", "shop")
	for i := range 200 {
		w.proxy.Add(egress.Row{IID: "crm", Host: fmt.Sprintf("h%d.acme.dev", i), Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
		w.proxy.Add(egress.Row{IID: "shop", Host: fmt.Sprintf("h%d.acme.dev", i), Port: 443, Result: egress.CodeHost, Conns: 1}, w.now)
	}
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 1}, egress.Reading{IID: "shop", Day: egress.Day(w.now), Bytes: 1})
	var statements []string
	traced, err := storetest.WithFault(context.Background(), w.st, func(query string) error {
		statements = append(statements, strings.Fields(query)[2])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	if _, err := NewIngester(NewStore(traced, w.log.now), w.spool, w.in.log).round(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Between two notes of a long tunnel a file has the readings alone.
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 2})
	if _, err := NewIngester(NewStore(traced, w.log.now), w.spool, w.in.log).round(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"MarkAddonEgressFile", "LockAddonEgressInstalls", "LookUpAddonEgressHours", "AddAddonEgressLog", "RaiseAddonEgressMeters",
		"MarkAddonEgressFile", "LockAddonEgressInstalls", "RaiseAddonEgressMeters"}
	if !slices.Equal(statements, want) {
		t.Errorf("the statements of two files are %q, want %q", statements, want)
	}
}

// Ten thousand names of an addon under its mask in an hour are at most 257 rows, and none of their
// connections and bytes is lost.
func TestRoundBoundsTheHour(t *testing.T) {
	w := newWorld(t, "crm")
	const names, perFlush = 10_000, 500
	for i := range names {
		w.proxy.Add(egress.Row{IID: "crm", Host: fmt.Sprintf("h%d.example.com", i), Mask: "*.example.com", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 2, Down: 3}, w.now)
		if i%perFlush == perFlush-1 {
			w.flush()
			w.ingest()
		}
	}
	got := w.lines(`SELECT concat_ws(' ', count(*), sum(conns), sum(up), sum(down), count(*) FILTER (WHERE host = '*.example.com')) FROM addon_egress_log`)
	rows, rest, _ := strings.Cut(got[0], " ")
	if rest != "10000 20000 30000 1" || rows != "256" && rows != "257" {
		t.Errorf("rows, connections, bytes up and down, rows of the mask: %s", got[0])
	}
}

// An installation removed while its last files were on their way keeps its journal, which is asked
// after it is gone (В21), and gets no budget back, which went with it (§9.4).
func TestRoundOfARemovedInstallation(t *testing.T) {
	w := newWorld(t, "crm")
	w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = $1`, w.now.Unix())
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 1}, w.now)
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 1})
	if got := w.ingest(); got != (taken{files: 1}) {
		t.Errorf("%+v", got)
	}
	w.wantJournal("crm 0 api.acme.dev:443 proxy ok 1 1 0 0")
	w.wantUsed()
}

// The spool may not be there at all.
func TestRoundWithoutASpool(t *testing.T) {
	w := newWorld(t)
	if _, err := NewIngester(w.log, w.spool+"/none", w.in.log).round(context.Background()); err == nil {
		t.Error("no spool and no error")
	}
}

// Counts at the end of what a file may hold add up without an end of BIGINT, file after file: one the
// database refused would hold up all that come after it.
func TestRoundTakesTheHighestCounts(t *testing.T) {
	w := newWorld(t, "crm")
	const most = 1 << 50
	for n := range 3 {
		w.put(n, fmt.Sprintf(`{"log":{"iid":"crm","hour":%d,"host":"api.acme.dev","port":443,"result":"ok","conns":%d,"up":%d,"down":%d}}`+"\n"+`{"meter":{"iid":"crm","day":%d,"bytes":%d}}`+"\n",
			hour, most, most, most, egress.Day(noon), most))
	}
	if got := w.ingest(); got != (taken{files: 3}) {
		t.Errorf("%+v", got)
	}
	w.wantJournal(fmt.Sprintf("crm 0 api.acme.dev:443 proxy ok %d %d %d 0", most, most, most))
	w.wantUsed(fmt.Sprintf("crm 0 egress %d", most))
}

// A round that did not take everything in has a line in the log with why, and those that follow add up
// to one every ten minutes, with nothing left out: a proxy gone wrong must not fill the log.
func TestRoundsThatMissSomethingAreLogged(t *testing.T) {
	w := newWorld(t, "crm")
	var log bytes.Buffer
	w.in.log = slog.New(slog.NewTextHandler(&log, nil))
	lines := func(want ...string) {
		t.Helper()
		got := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
		if log.Len() == 0 {
			got = nil
		}
		log.Reset()
		if len(got) != len(want) {
			t.Fatalf("%d lines of the log, want %d: %q", len(got), len(want), got)
		}
		for i, line := range got {
			if !strings.Contains(line, want[i]) {
				t.Errorf("the log has %q, want %q in it", line, want[i])
			}
		}
	}
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
	w.flush()
	w.in.tick(context.Background())
	lines()

	w.put(1, "no line of ours\n"+`{"lost":2}`+"\n")
	w.in.tick(context.Background())
	lines("unread_files=0 bad_lines=1 of_no_installation=0 lost_by_the_proxy=2")
	for n := range 3 {
		w.put(2+n, `{"lost":5}`+"\n")
		w.in.tick(context.Background())
	}
	lines()
	w.now = w.now.Add(relogEvery)
	w.in.tick(context.Background())
	lines("lost_by_the_proxy=15")
	w.now = w.now.Add(relogEvery)
	w.in.tick(context.Background())
	lines()

	w.in.dir += "/none"
	w.in.tick(context.Background())
	w.in.tick(context.Background())
	lines("err=\"egresslog: the spool: open")
	stopped, stop := context.WithCancel(context.Background())
	stop()
	w.now = w.now.Add(relogEvery)
	w.in.tick(stopped)
	lines()
}
