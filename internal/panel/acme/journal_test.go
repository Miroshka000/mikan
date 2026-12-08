package acme

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// The latest attempt comes first, the list stays short, a long answer of the CA is cut,
// and a restart of the panel finds the list again.
func TestJournalKeepsTheLatestAttempts(t *testing.T) {
	dir := t.TempDir()
	j := newJournal(dir, quiet)
	if got := j.List(); len(got) != 0 {
		t.Fatalf("a new journal lists %d", len(got))
	}
	at := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	for i := range journalLen + 3 {
		j.Add(Attempt{At: at.Add(time.Duration(i) * time.Minute), CA: CALetsEncrypt, Error: CodePort80Busy, Holder: "nginx"})
	}
	j.Add(Attempt{At: at.Add(time.Hour), CA: CALetsEncrypt, Detail: strings.Repeat("x", detailMax+50)})

	got := newJournal(dir, quiet).List()
	if len(got) != journalLen {
		t.Fatalf("%d attempts kept, want %d", len(got), journalLen)
	}
	if !got[0].At.Equal(at.Add(time.Hour)) || got[0].Error != "" {
		t.Fatalf("the latest is not first: %+v", got[0])
	}
	if n := len([]rune(got[0].Detail)); n != detailMax+1 {
		t.Fatalf("detail of %d runes, want %d with the ellipsis", n, detailMax+1)
	}
	if got[1].Holder != "nginx" || got[1].Error != CodePort80Busy {
		t.Fatalf("the failure is not kept: %+v", got[1])
	}
}

// A journal that cannot be written keeps the attempt in memory and the log says why; a file
// that cannot be read is an empty list, said in the log too. A journal never written is no
// fault.
func TestJournalSaysWhatItCouldNotKeep(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	newJournal(t.TempDir(), logger).List()
	if log.Len() != 0 {
		t.Fatalf("no file yet is no fault: %s", log.String())
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := newJournal(filepath.Join(file, "acme"), logger)
	j.Add(Attempt{At: time.Now(), CA: CALetsEncrypt})
	if len(j.List()) != 1 || !strings.Contains(log.String(), "acme: attempts not saved") {
		t.Fatalf("the attempt: %+v, the log: %s", j.List(), log.String())
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, journalFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if got := newJournal(dir, logger).List(); len(got) != 0 || !strings.Contains(log.String(), "acme: attempts not read") {
		t.Fatalf("a broken file: %+v, the log: %s", got, log.String())
	}
}
