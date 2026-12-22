package v3migrate

import (
	"slices"
	"testing"

	"mikan/internal/panel/addons/spec"
)

// Each right is told in both languages with the scopes of the table; the three the spec says nothing
// changes for (§16.9.1) have no word of a change, and one v3 has no scope for says why.
func TestExplainTellsEveryRight(t *testing.T) {
	same := []string{"nodes:read", "inbounds:read", "billing:invoice"}
	all := make([]string, 0, len(rights))
	for _, r := range slices.Backward(rights) {
		all = append(all, r.name)
	}
	got := Explain(all)
	if len(got) != len(rights) {
		t.Fatalf("%d lines for %d rights", len(got), len(rights))
	}
	for i, line := range got {
		r := rights[i]
		if line.Right != r.name || !slices.Equal(lines(line.Scopes), lines(r.opens)) {
			t.Errorf("line %d is %s with %q, want %s with %q", i, line.Right, lines(line.Scopes), r.name, lines(r.opens))
		}
		if line.Was.Ru == "" || line.Was.En == "" {
			t.Errorf("%s: %+v says nothing of what it was", r.name, line.Was)
		}
		if silent := line.Changes == (spec.Text{}); silent != slices.Contains(same, r.name) || !silent && (line.Changes.Ru == "" || line.Changes.En == "") {
			t.Errorf("%s: what changes is %+v", r.name, line.Changes)
		}
	}
}

// Only the rights the installation had are told, each once; one that is none of v2's comes last.
func TestExplainTellsWhatWasApproved(t *testing.T) {
	var got []string
	for _, line := range Explain([]string{"admin", "ui", "users:read", "ui", "admin"}) {
		got = append(got, line.Right)
		if unknown := line.Right == "admin"; unknown && (len(line.Scopes) > 0 || line.Was != (spec.Text{}) || line.Changes != noSuchRight) {
			t.Errorf("an unknown right: %+v", line)
		}
	}
	if want := []string{"users:read", "ui", "admin"}; !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
	if got := Explain(nil); len(got) != 0 {
		t.Errorf("no rights: %+v", got)
	}
}

// The window may do as it likes with the lines: the table Carry goes by stays as it was.
func TestExplainKeepsTheTable(t *testing.T) {
	Explain([]string{"users:all"})[0].Scopes[0].Fields = personal
	if got := lines(rightsOf(t, "users:all").opens); !slices.Equal(got, []string{"users:read{all}"}) {
		t.Errorf("the table opens %q now", got)
	}
}
