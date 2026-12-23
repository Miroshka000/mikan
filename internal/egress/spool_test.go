package egress

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const spoolProcess = "0123456789abcdef"

func writeSpool(t *testing.T, dir string, n int, raw string) string {
	t.Helper()
	name := spoolName(noon, spoolProcess, n) + spoolExt
	if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// The panel lists the finished files alone, the oldest first.
func TestSpoolFiles(t *testing.T) {
	dir := t.TempDir()
	want := []string{writeSpool(t, dir, 1, ""), writeSpool(t, dir, 2, ""), writeSpool(t, dir, 10, "")}
	for _, name := range []string{spoolName(noon, spoolProcess, 3) + partExt, "x.jsonl", "..jsonl", ".hidden", spoolName(noon, "zz", 4) + spoolExt, want[0] + ".jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, spoolName(noon, spoolProcess, 5)+spoolExt), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := SpoolFiles(dir); err != nil || !slices.Equal(got, want) {
		t.Errorf("%v %v, want %v", got, err, want)
	}
	if _, err := SpoolFiles(filepath.Join(dir, "none")); err == nil {
		t.Error("no directory, no error")
	}
}

// The spool is another user's: a line that is not the journal's is counted and passed over, and
// the rest of the file is read. What it says twice comes out once.
func TestReadSpoolPassesOverBadLines(t *testing.T) {
	const row = `{"log":{"iid":"crm","hour":1797940800,"host":"api.acme.dev","port":443,"result":"ok","conns":1,"up":2,"down":3}}`
	const reading = `{"meter":{"iid":"crm","day":1797897600,"bytes":5}}`
	const closed = `{"closed":{"iid":"crm","host":"*.acme.dev"}}`
	dir := t.TempDir()
	good := strings.Join([]string{row, row, reading, strings.Replace(reading, `:5}`, `:4}`, 1), closed, closed, `{"lost":3}`,
		strings.Replace(row, `"api.acme.dev"`, `"*.acme.dev"`, 1), strings.Replace(row, `"api.acme.dev","port":443`, `"other","port":0`, 1)}, "\n") + "\n"
	got, err := ReadSpool(dir, writeSpool(t, dir, 1, good), noon)
	want := []Row{
		{IID: "crm", Hour: 1797940800, Host: "api.acme.dev", Port: 443, Result: CodeOK, Conns: 2, Up: 4, Down: 6},
		{IID: "crm", Hour: 1797940800, Host: "*.acme.dev", Port: 443, Result: CodeOK, Conns: 1, Up: 2, Down: 3},
		{IID: "crm", Hour: 1797940800, Host: "other", Result: CodeOK, Conns: 1, Up: 2, Down: 3},
	}
	if err != nil || got.Bad != 0 || got.Lost != 3 || !slices.Equal(got.Rows, want) || !slices.Equal(got.Readings, []Reading{{"crm", 1797897600, 5}}) ||
		!slices.Equal(got.Closed, []ClosedName{{"crm", "*.acme.dev"}}) {
		t.Fatalf("the lines the cases are made of: %+v %v", got, err)
	}
	for name, line := range map[string]string{
		"no JSON":                  `iid=crm`,
		"nothing in it":            `{}`,
		"two things in one":        `{"lost":1,"meter":{"iid":"crm","day":1797897600,"bytes":5}}`,
		"an unknown field":         strings.Replace(row, `"iid"`, `"path":"/x","iid"`, 1),
		"a bad iid":                strings.Replace(row, `crm`, `C R M`, 1),
		"a host of no form":        strings.Replace(row, `api.acme.dev`, `API.acme.dev`, 1),
		"an address":               strings.Replace(row, `api.acme.dev`, `127.0.0.1`, 1),
		"a mask of no form":        strings.Replace(row, `"port"`, `"mask":"acme.dev","port"`, 1),
		"no hour":                  strings.Replace(row, `1797940800`, `1797940801`, 1),
		"an hour to come":          strings.Replace(row, `1797940800`, `1797948000`, 1),
		"an hour long past":        strings.Replace(row, `1797940800`, `0`, 1),
		"a port of none":           strings.Replace(row, `443`, `70000`, 1),
		"a result of none":         strings.Replace(row, `"ok"`, `"scheme"`, 1),
		"a count below zero":       strings.Replace(row, `"up":2`, `"up":-2`, 1),
		"a count over all":         strings.Replace(row, `"up":2`, `"up":9223372036854775807`, 1),
		"a day of none":            strings.Replace(reading, `1797897600`, `1797940800`, 1),
		"a day to come":            strings.Replace(reading, `1797897600`, `1797984000`, 1),
		"a reading over all":       strings.Replace(reading, `:5}`, `:9223372036854775807}`, 1),
		"losses below zero":        `{"lost":-1}`,
		"losses over all":          `{"lost":9223372036854775807}`,
		"a line without end":       strings.Repeat("x", spoolLineMax+1),
		"half of the row":          row[:len(row)/2],
		"a closed name of no form": strings.Replace(closed, `acme`, `A cme`, 1),
		"a closed name and losses": strings.Replace(closed, `{"closed"`, `{"lost":1,"closed"`, 1),
		"a reading of no iid":      strings.Replace(reading, `crm`, ``, 1),
	} {
		got, err := ReadSpool(dir, writeSpool(t, dir, 1, line+"\n"+row+"\n"), noon)
		if err != nil || got.Bad != 1 || len(got.Rows) != 1 || got.Rows[0].Conns != 1 || got.Lost != 0 || len(got.Readings) != 0 || len(got.Closed) != 0 {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	// The limit falls between two lines of 128 bytes.
	big := strings.Repeat(fmt.Sprintf("%-127s\n", `{"lost":1}`), spoolFileMax/128)
	if got, err := ReadSpool(dir, writeSpool(t, dir, 1, big), noon); err != nil || got.Bad != 0 || got.Lost != spoolFileMax/128 {
		t.Errorf("a file at the limit: %+v %v", got, err)
	}
	if got, err := ReadSpool(dir, writeSpool(t, dir, 1, big+row+"\n"), noon); err != nil || got.Bad != 1 || got.Lost != spoolFileMax/128 || len(got.Rows) != 0 {
		t.Errorf("a file over the limit: %+v %v", got, err)
	}
	if got, err := ReadSpool(dir, writeSpool(t, dir, 1, ""), noon); err != nil || got.Bad != 0 || len(got.Rows) != 0 {
		t.Errorf("an empty file: %+v %v", got, err)
	}
}

// Whatever stands at the name of a file, the reader neither leaves the directory nor waits: a
// proxy that was broken into plants links and pipes there.
func TestReadSpoolReadsFilesAlone(t *testing.T) {
	dir := t.TempDir()
	name := spoolName(noon, spoolProcess, 1) + spoolExt
	if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSpool(dir, name, noon); err == nil {
		t.Error("a directory is read")
	}
	for _, bad := range []string{"x.jsonl", spoolName(noon, spoolProcess, 3) + partExt} {
		if err := os.WriteFile(filepath.Join(dir, bad), []byte(`{"lost":1}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadSpool(dir, bad, noon); err == nil {
			t.Errorf("%q is read: %+v", bad, got)
		}
	}
	for _, bad := range []string{"../" + name, "", "."} {
		if _, err := ReadSpool(dir, bad, noon); err == nil {
			t.Errorf("%q is read", bad)
		}
	}
	if runtime.GOOS == "windows" {
		return // a link needs a right the tests do not have there
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte(`{"lost":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := spoolName(noon, spoolProcess, 2) + spoolExt
	if err := os.Symlink(secret, filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadSpool(dir, link, noon); err == nil {
		t.Errorf("a link out of the directory is read: %+v", got)
	}
	if got, err := SpoolFiles(dir); err != nil || slices.Contains(got, link) {
		t.Errorf("a link is listed: %v %v", got, err)
	}
}

// A row folded for the journal's limit keeps the port of its mask, whose ports the list bounds;
// the row of all the rest has none, or an addon would make a row of every port.
func TestRowFolded(t *testing.T) {
	r := Row{IID: "crm", Hour: 3600, Host: "a.example.com", Mask: "*.example.com", Port: 443, Result: CodeOK, Conns: 1, Up: 2, Down: 3}
	want := r
	want.Host = "*.example.com"
	if got := r.Folded(); got != want {
		t.Errorf("%+v", got)
	}
	r.Mask, want.Mask, want.Host, want.Port = "", "", JournalOther, 0
	if got := r.Folded(); got != want || got.Folded() != want {
		t.Errorf("%+v", got)
	}
}
