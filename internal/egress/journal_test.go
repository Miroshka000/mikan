package egress

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func newJournal(t *testing.T) (*Journal, string) {
	t.Helper()
	dir := t.TempDir()
	j, err := NewJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

// drain reads the whole spool and takes its files away, as the panel does.
func drain(t *testing.T, dir string, now time.Time) Batch {
	t.Helper()
	var all Batch
	for _, name := range spoolFiles(t, dir) {
		b, err := ReadSpool(dir, name, now)
		if err != nil {
			t.Fatal(err)
		}
		all.Rows, all.Readings = append(all.Rows, b.Rows...), append(all.Readings, b.Readings...)
		all.Closed = append(all.Closed, b.Closed...)
		all.Lost, all.Bad = all.Lost+b.Lost, all.Bad+b.Bad
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return all
}

func spoolFiles(t *testing.T, dir string) []string {
	t.Helper()
	names, err := SpoolFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func flush(t *testing.T, j *Journal, now time.Time, readings ...Reading) {
	t.Helper()
	if err := j.Flush(readings, now); err != nil {
		t.Fatal(err)
	}
}

// Records of one host, port and result in one hour are one row of the spool; refusals are
// counted, not listed. No row has a path: it has no field for one.
func TestJournalSumsUp(t *testing.T) {
	j, dir := newJournal(t)
	hour := noon.Unix()
	j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1, Up: 10, Down: 100}, noon)
	j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Up: 1, Down: 2}, noon.Add(59*time.Minute))
	j.Add(Row{IID: "crm", Host: "b.example.com", Mask: "*.example.com", Port: 443, Result: CodeOK, Conns: 1}, noon)
	for range 1000 {
		j.Add(Row{IID: "crm", Host: "n1.example.net", Port: 443, Result: CodeHost, Conns: 1}, noon)
	}
	j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon.Add(time.Hour))
	j.Add(Row{IID: "crm", Port: 80, Result: CodeHost, Conns: 1}, noon) // CONNECT 127.0.0.1:80
	flush(t, j, noon, Reading{"crm", Day(noon), 113})
	got := drain(t, dir, noon.Add(time.Hour))
	want := []Row{
		{IID: "crm", Hour: hour, Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1, Up: 11, Down: 102},
		{IID: "crm", Hour: hour, Host: "b.example.com", Mask: "*.example.com", Port: 443, Result: CodeOK, Conns: 1},
		{IID: "crm", Hour: hour, Host: "n1.example.net", Port: 443, Result: CodeHost, Conns: 1000},
		{IID: "crm", Hour: hour, Host: JournalOther, Result: CodeHost, Conns: 1},
		{IID: "crm", Hour: hour + 3600, Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1},
	}
	if !slices.Equal(got.Rows, want) || !slices.Equal(got.Readings, []Reading{{"crm", Day(noon), 113}}) || got.Lost != 0 || got.Bad != 0 {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	flush(t, j, noon)
	if names, err := os.ReadDir(dir); err != nil || len(names) != 0 {
		t.Errorf("a flush of nothing leaves %v %v", names, err)
	}
}

// One installation cannot fill the journal with names or ports of its own making: past its
// share the rows go to the mask that let them through, or to one of other without a port.
func TestJournalFoldsHosts(t *testing.T) {
	j, dir := newJournal(t)
	for i := range 10_000 {
		j.Add(Row{IID: "crm", Host: fmt.Sprintf("h%d.example.com", i), Mask: "*.example.com", Port: 443, Result: CodeOK, Conns: 1, Up: 1}, noon)
		j.Add(Row{IID: "crm", Host: fmt.Sprintf("h%d.example.org", i), Port: i + 1, Result: CodeHost, Conns: 1}, noon)
	}
	j.Add(Row{IID: "shop", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	flush(t, j, noon)
	got := drain(t, dir, noon)
	conns, folded := map[Code]int64{}, map[string]Row{}
	for _, r := range got.Rows {
		conns[r.Result] += r.Conns
		if r.Host == JournalOther || strings.HasPrefix(r.Host, MaskPrefix) {
			folded[r.Host] = r
		}
	}
	if len(got.Rows) != JournalHostsPerHour+3 || conns[CodeOK] != 10_001 || conns[CodeHost] != 10_000 || got.Lost != 0 {
		t.Errorf("%d rows, %v, %d lost", len(got.Rows), conns, got.Lost)
	}
	if m, o := folded["*.example.com"], folded[JournalOther]; m.Port != 443 || m.Mask != "*.example.com" || m.Up != m.Conns || o.Port != 0 || o.Result != CodeHost {
		t.Errorf("%+v %+v", m, o)
	}
	if !slices.ContainsFunc(got.Rows, func(r Row) bool { return r.IID == "shop" && r.Host == "api.acme.dev" }) {
		t.Error("another installation's row is gone")
	}
}

// The names an addon makes up do not push the hosts it does reach out of the journal: refusals keep
// to half of the rows, and a row of an exact host of the list is never folded, whatever end the
// addon or the host has brought the connection to.
func TestJournalKeepsTheHostsReached(t *testing.T) {
	j, dir := newJournal(t)
	for i := range JournalHostsPerHour {
		j.Add(Row{IID: "crm", Host: fmt.Sprintf("x%d.evil.example", i), Port: 443, Result: CodeHost, Conns: 1}, noon)
	}
	for i := range JournalHostsPerHour {
		j.Add(Row{IID: "crm", Host: fmt.Sprintf("m%d.example.com", i), Mask: "*.example.com", Port: 443, Result: CodeOK, Conns: 1}, noon)
	}
	const host = "api.acme.dev"
	for _, r := range []struct {
		Row
		kept bool
	}{
		{Row{Result: CodeOK}, true},
		{Row{Result: CodeHelloInvalid, Up: 4 << 20}, true},
		{Row{Result: CodeNotTLS}, true},
		{Row{Result: CodeTooLarge}, true},
		{Row{Result: CodeAddress}, true},
		{Row{Result: CodeBudget}, false},         // refused before anybody looked at the name
		{Row{Result: CodeBudget, Down: 1}, true}, // broken off once it carried something
		{Row{Result: CodeLimit}, false},
		{Row{Result: CodePort}, false},
		{Row{Result: CodeDNS, Mask: "*.acme.dev"}, false},
	} {
		r.IID, r.Host, r.Port, r.Conns = "crm", host, 8443, 1
		j.Add(r.Row, noon)
		r.Hour = noon.Unix()
		if _, there := j.rows[r.key()]; there != r.kept {
			t.Errorf("%s with %d bytes up, mask %q: has a row of its own: %v", r.Result, r.Up, r.Mask, there)
		}
	}
	flush(t, j, noon)
	refused := 0
	for _, r := range drain(t, dir, noon).Rows {
		if r.Result == CodeHost && r.Host != JournalOther {
			refused++
		}
	}
	if refused != JournalHostsPerHour/2 {
		t.Errorf("%d rows of refusals", refused)
	}
}

// While the panel does not take the files, the spool stops at its limit; the rows wait in
// memory and sum up, and past the memory's own limit records are lost and counted. Once there
// is room again the next file has the rest and the count.
func TestJournalSpoolLimit(t *testing.T) {
	j, dir := newJournal(t)
	j.maxFiles, j.maxRows = 3, 20
	for i := range 3 {
		j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
		flush(t, j, noon.Add(time.Duration(i)*time.Second))
	}
	for i := range 25 {
		j.Add(Row{IID: fmt.Sprintf("a%d", i), Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
		j.Add(Row{IID: "a0", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon) // sums up, whatever the limit
	}
	j.Close(ClosedName{"crm", "x.evil.example"})
	for range 2 {
		if err := j.Flush([]Reading{{"crm", Day(noon), 7}}, noon); !errors.Is(err, ErrSpoolFull) {
			t.Fatalf("over the limit: %v", err)
		}
	}
	if got := drain(t, dir, noon); len(got.Rows) != 3 || got.Lost != 0 || len(got.Readings) != 0 {
		t.Errorf("before: %+v", got)
	}
	j.Add(Row{IID: "a1", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	flush(t, j, noon, Reading{"crm", Day(noon), 5})
	got := drain(t, dir, noon)
	if len(got.Rows) != 20 || got.Lost != 5 || got.Rows[0].Conns != 26 || got.Rows[1].Conns != 2 || !slices.Equal(got.Readings, []Reading{{"crm", Day(noon), 7}}) ||
		!slices.Equal(got.Closed, []ClosedName{{"crm", "x.evil.example"}}) {
		t.Errorf("after: %d rows, %d lost, %+v", len(got.Rows), got.Lost, got)
	}
	flush(t, j, noon)
	if got := drain(t, dir, noon); got.Lost != 0 || len(got.Rows) != 0 {
		t.Errorf("told twice: %+v", got)
	}
}

// The size of the spool is bounded as well as the number of its files.
func TestJournalSpoolBytes(t *testing.T) {
	j, dir := newJournal(t)
	j.maxBytes = 150
	j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	flush(t, j, noon)
	j.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	if err := j.Flush(nil, noon); !errors.Is(err, ErrSpoolFull) {
		t.Errorf("over the limit: %v", err)
	}
	if got := drain(t, dir, noon); len(got.Rows) != 1 {
		t.Errorf("%+v", got)
	}
	flush(t, j, noon)
	if got := drain(t, dir, noon); len(got.Rows) != 1 {
		t.Errorf("the row that waited: %+v", got)
	}
}

// More rows than a file holds go to several files, each whole and within what the reader takes.
func TestJournalSplitsFiles(t *testing.T) {
	j, dir := newJournal(t)
	label := strings.Repeat("a", 60)
	for i := range 40 {
		for h := range JournalHostsPerHour {
			j.Add(Row{IID: fmt.Sprintf("a%d", i), Host: fmt.Sprintf("h%d.%s.%s.%s.example", h, label, label, label), Port: 443, Result: CodeOK, Conns: 1}, noon)
		}
	}
	flush(t, j, noon)
	files := spoolFiles(t, dir)
	if len(files) < 2 {
		t.Fatalf("%d files", len(files))
	}
	for _, f := range files {
		if fi, err := os.Stat(filepath.Join(dir, f)); err != nil || fi.Size() > spoolFileMax {
			t.Errorf("%s: %d bytes, %v", f, fi.Size(), err)
		}
	}
	if got := drain(t, dir, noon); len(got.Rows) != 40*JournalHostsPerHour || got.Bad != 0 {
		t.Errorf("%d rows, %d bad", len(got.Rows), got.Bad)
	}
}

// A process that died in the middle of a file left a .part: nobody reads it, and the next one
// clears it away without touching the finished files.
func TestJournalClearsParts(t *testing.T) {
	dir := t.TempDir()
	first, err := NewJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	first.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	flush(t, first, noon)
	part := filepath.Join(dir, spoolName(noon, "0123456789abcdef", 9)+partExt)
	if err := os.WriteFile(part, []byte(`{"log":{"iid":"crm"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := len(spoolFiles(t, dir)); n != 1 {
		t.Fatalf("%d files to read", n)
	}
	second, err := NewJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Errorf("the part is still there: %v", err)
	}
	second.Add(Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1}, noon)
	flush(t, second, noon)
	if n := len(spoolFiles(t, dir)); n != 2 {
		t.Errorf("%d files: the second process wrote over the first one's", n)
	}
	if _, err := NewJournal(filepath.Join(dir, "none")); err == nil {
		t.Error("a journal without its directory")
	}
}

// Tunnels write down while a flush goes on, and nothing is counted twice or lost.
func TestJournalConcurrent(t *testing.T) {
	j, dir := newJournal(t)
	m := NewMeter()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for range 500 {
				j.Add(Row{IID: fmt.Sprintf("a%d", g%4), Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 1, Up: 1}, noon)
				m.Add(fmt.Sprintf("a%d", g%4), 1, noon)
			}
		})
	}
	stop := make(chan struct{})
	var flushes sync.WaitGroup
	flushes.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				if err := j.Flush(m.Changed(noon), noon); err != nil {
					t.Error(err)
				}
			}
		}
	})
	wg.Wait()
	close(stop)
	flushes.Wait()
	flush(t, j, noon, m.Changed(noon)...)
	conns, metered := map[string]int64{}, map[string]int64{}
	got := drain(t, dir, noon)
	for _, r := range got.Rows {
		conns[r.IID] += r.Conns
	}
	for _, r := range got.Readings {
		metered[r.IID] = max(metered[r.IID], r.Bytes)
	}
	want := map[string]int64{"a0": 1000, "a1": 1000, "a2": 1000, "a3": 1000}
	if !maps.Equal(conns, want) || !maps.Equal(metered, want) {
		t.Errorf("%v %v", conns, metered)
	}
}
