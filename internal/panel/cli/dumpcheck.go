package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"mikan/internal/panel/store"
)

// dumpEntryTypes are the kinds of object a dump of the panel's tables holds. pg_restore
// runs what an archive's entries say as the database role it connects as, so an archive
// with anything else (a function, a trigger, an extension, a rule) is refused before it
// runs: a backup that came from a chat or a download must not bring code along.
var dumpEntryTypes = []string{
	// Longest first: "TABLE DATA" before "TABLE".
	"SEQUENCE OWNED BY", "FK CONSTRAINT", "SEQUENCE SET", "TABLE DATA",
	"CONSTRAINT", "SEQUENCE", "DEFAULT", "COMMENT", "SCHEMA", "TABLE", "INDEX",
}

// checkDump lists an archive's entries (pg_restore -l reads the file alone), refuses one with
// an entry the panel's own dumps never have, and gives the list to restore (restoreList).
func checkDump(ctx context.Context, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "pg_restore", "--list", path)
	cmd.Env = []string{} // reads a file, needs nothing from the panel
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("pg_restore --list failed: %w%s", err, toolOutput("", stderr.String()))
	}
	return restoreList(out)
}

// restoreList checks an archive's list and gives the entries to restore. The panel's own
// functions and triggers (store.Routines) are the one kind of code a dump of its schema has:
// they pass the check by their names and are left out, and the panel makes them itself after
// the restore, so the archive's are never run.
func restoreList(list []byte) ([]byte, error) {
	var keep bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(list))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		// "<id>; <catalog oid> <oid> <TYPE> <schema> <name> <owner>"
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasSuffix(fields[0], ";") {
			return nil, fmt.Errorf("the archive has an entry this panel cannot read: %q", line)
		}
		entry := fields[3:]
		if ownRoutine(entry) {
			continue
		}
		rest := strings.Join(entry, " ")
		known := false
		for _, typ := range dumpEntryTypes {
			if rest == typ || strings.HasPrefix(rest, typ+" ") {
				known = true
				break
			}
		}
		if !known {
			return nil, fmt.Errorf("the archive is not a dump of this panel's tables: it has %q", rest)
		}
		keep.WriteString(line)
		keep.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return keep.Bytes(), nil
}

// ownRoutine says whether an entry, from its type on, is one of the panel's own routines:
// "FUNCTION <schema> <name> [<owner>]" or "TRIGGER <schema> <table> <name> [<owner>]".
func ownRoutine(entry []string) bool {
	for _, r := range store.Routines() {
		switch {
		case entry[0] != r.Kind:
		case r.Kind == "FUNCTION" && (len(entry) == 3 || len(entry) == 4) && entry[2] == r.Name:
			return true
		case r.Kind == "TRIGGER" && (len(entry) == 4 || len(entry) == 5) && entry[2] == r.Table && entry[3] == r.Name:
			return true
		}
	}
	return false
}
