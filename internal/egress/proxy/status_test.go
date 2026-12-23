package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// loggedHealth is a health with its log.
func loggedHealth(dir string) (*health, *bytes.Buffer) {
	var log bytes.Buffer
	return newHealth(dir, slog.New(slog.NewTextHandler(&log, nil))), &log
}

func mustReadStatus(t *testing.T, dir string) Status {
	t.Helper()
	st, err := ReadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// The status says which part is out of order, and the log says so once: when it breaks and when
// it works again.
func TestHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		h, log := loggedHealth(dir)
		noBridge, noFile := errors.New("no such address"), errors.New("no such file")
		h.listener(noBridge)
		h.policy(0, noFile)
		for range 3 {
			h.listener(noBridge)
		}
		got := mustReadStatus(t, dir)
		if got.Format != StatusFormat || got.At != time.Now().UnixMilli() || got.Listening || got.Seq != 0 ||
			!maps.Equal(got.Problems, map[string]string{partListener: noBridge.Error(), partPolicy: noFile.Error()}) {
			t.Errorf("%+v", got)
		}
		if n := strings.Count(log.String(), noBridge.Error()); n != 1 {
			t.Errorf("the log has it %d times:\n%s", n, log)
		}
		if err := got.Check(time.Now()); err == nil || !strings.Contains(err.Error(), noBridge.Error()) {
			t.Errorf("without an address: %v", err)
		}

		h.listener(nil)
		if err := mustReadStatus(t, dir).Check(time.Now()); err == nil || !strings.Contains(err.Error(), noFile.Error()) {
			t.Errorf("without a policy: %v", err)
		}
		h.policy(7, nil)
		h.spool(errors.New("the spool is full"))
		time.Sleep(statusStale)
		got = mustReadStatus(t, dir)
		if err := got.Check(time.Now()); err != nil || got.Seq != 7 || !got.Listening || len(got.Problems) != 1 {
			t.Errorf("%+v: %v", got, err)
		}
		time.Sleep(time.Second)
		if err := got.Check(time.Now()); err == nil || !strings.Contains(err.Error(), "ago") {
			t.Errorf("a status nobody renews: %v", err)
		}
		h.spool(nil)
		if err := mustReadStatus(t, dir).Check(time.Now()); err != nil {
			t.Errorf("renewed: %v", err)
		}
		h.policy(8, errors.New("not JSON")) // the caller gives no policy with an error
		if err := mustReadStatus(t, dir).Check(time.Now()); err == nil || !strings.Contains(err.Error(), "not JSON") {
			t.Errorf("a policy that went bad: %v", err)
		}
		if n := strings.Count(log.String(), "\n"); n != 7 {
			t.Errorf("%d lines of the log, want one a change:\n%s", n, log)
		}
	})
}

// A status that cannot be written is told of in the log, and holds up nothing.
func TestHealthWithoutADirectory(t *testing.T) {
	h, log := loggedHealth(filepath.Join(t.TempDir(), "gone"))
	h.listener(nil)
	h.policy(1, nil)
	if n := strings.Count(log.String(), "gone"); n != 1 {
		t.Errorf("the log has it %d times:\n%s", n, log)
	}
	if _, err := ReadStatus(h.dir); err == nil {
		t.Error("there is a status")
	}
}

// What a proxy that was killed left half written goes with the next start.
func TestStatusLeftHalfWritten(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, StatusFile+unfinished)
	if err := os.WriteFile(left, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{SpoolDir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("it is still there: %v", err)
	}
}

// The proxy reads what addons send, so what it wrote is read with the same care as its spool.
func TestReadStatusRefuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, StatusFile)
	good, err := json.Marshal(Status{Format: StatusFormat, At: 1, Listening: true, Seq: 2})
	if err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(string(good))
	if st, err := ReadStatus(dir); err != nil || st.Seq != 2 {
		t.Fatalf("the status the cases are made of: %+v %v", st, err)
	}
	for name, raw := range map[string]string{
		"empty":          "",
		"cut short":      string(good[:10]),
		"another format": strings.Replace(string(good), `"format":1`, `"format":2`, 1),
		"unknown field":  strings.Replace(string(good), `"seq"`, `"extra":1,"seq"`, 1),
		"too long":       strings.Replace(string(good), `"seq"`, fmt.Sprintf(`"problems":{"x":%q},"seq"`, strings.Repeat("x", statusMaxBytes)), 1),
	} {
		write(raw)
		if st, err := ReadStatus(dir); err == nil {
			t.Errorf("%s: %+v", name, st)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if st, err := ReadStatus(dir); err == nil {
		t.Errorf("a link out of the directory: %+v", st)
	}
}

// However long the words of an error are, the status stays one that can be read.
func TestHealthBoundsItsWords(t *testing.T) {
	h, _ := loggedHealth(t.TempDir())
	long := errors.New(strings.Repeat("\x00\"слово", 1<<12))
	h.listener(long)
	h.policy(0, long)
	h.spool(long)
	if st := mustReadStatus(t, h.dir); len(st.Problems) != 3 {
		t.Errorf("%+v", st)
	}
}
