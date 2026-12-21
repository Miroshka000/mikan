package uibundle

import (
	"strings"
	"testing"
)

// The size of PAX records is the size POSIX writers give them, the length's own digits
// counted where they carry it to a power of ten too.
func TestPAXRecordsSize(t *testing.T) {
	for n := range 1100 {
		value := strings.Repeat("v", n)
		if got, want := paxRecordsSize(map[string]string{"k": value}), int64(len(paxRecords("k", value))); got != want {
			t.Fatalf("a value of %d bytes: %d, want %d", n, got, want)
		}
	}
	records := map[string]string{"path": "assets/app.js", "mtime": "1765000000.5"}
	if got, want := paxRecordsSize(records), int64(len(paxRecords("path", "assets/app.js", "mtime", "1765000000.5"))); got != want {
		t.Fatalf("two records: %d, want %d", got, want)
	}
}
