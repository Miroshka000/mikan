package api

import (
	stdflag "flag"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

var updateAccessDecisions = stdflag.Bool("update", false, "rewrite "+accessDecisionsFile)

const (
	accessDecisionsFile   = "testdata/access_decisions.tsv"
	accessDecisionsUpdate = "go test ./internal/panel/api/ -run TestAccessDecisionsSnapshot -update"
	accessAllowed         = "ok"
)

// accessCaller is one way besides the admin's own session into /api/v1: an API key of a
// scope, a support operator of a level with or without the extended mode.
type accessCaller struct {
	name string
	gate func(op *huma.Operation, mutating bool) (int, string)
}

func apiKeyCaller(scope string) accessCaller {
	return accessCaller{"key:" + scope, func(op *huma.Operation, mutating bool) (int, string) {
		return apiKeyGate(op, mutating, scope)
	}}
}

func supportCaller(level string, extended bool) accessCaller {
	name := "support:" + level
	if extended {
		name += "+extended"
	}
	g := db.SupportGrant{Level: level, Extended: extended}
	return accessCaller{name, func(op *huma.Operation, mutating bool) (int, string) {
		return supportGate(op, mutating, g)
	}}
}

var accessCallers = []accessCaller{
	apiKeyCaller("read"), apiKeyCaller("full"),
	supportCaller(support.LevelView, false), supportCaller(support.LevelView, true),
	supportCaller(support.LevelChange, false), supportCaller(support.LevelChange, true),
	supportCaller(support.LevelTerminal, false), supportCaller(support.LevelTerminal, true),
}

// What each operation lets an mk_ key and a support operator do is held to a snapshot, so
// that the later steps of v3 (mk_ keys as sets of scopes, the addon middleware) cannot change
// any of these decisions unnoticed (spec §6.2). A change on purpose rewrites the snapshot.
func TestAccessDecisionsSnapshot(t *testing.T) {
	got := accessDecisions(registeredOps(t))
	if *updateAccessDecisions {
		if err := os.WriteFile(accessDecisionsFile, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(accessDecisionsFile)
	if err != nil {
		t.Fatalf("%v (%s writes it)", err, accessDecisionsUpdate)
	}
	diffs := decisionDiffs(strings.ReplaceAll(string(raw), "\r\n", "\n"), got)
	for _, d := range diffs {
		t.Error(d)
	}
	if len(diffs) > 0 {
		t.Logf("a change on purpose: %s", accessDecisionsUpdate)
	}
}

// accessDecisions is the snapshot: a header, then a line an operation, by operationId, with
// "ok" or the refusal's code for each caller.
func accessDecisions(ops map[string]*huma.Operation) string {
	var b strings.Builder
	b.WriteString("# " + accessDecisionsUpdate + " writes this file\noperation")
	for _, c := range accessCallers {
		b.WriteString("\t" + c.name)
	}
	b.WriteString("\n")
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		// Only the addon listener serves an addon-only operation: no key or operator gets it.
		if mark, _ := ops[id].Metadata[addonMarkKey].(addonauth.Mark); mark.AddonOnly {
			continue
		}
		b.WriteString(id)
		for _, c := range accessCallers {
			b.WriteString("\t" + callerDecision(ops[id], c))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// callerDecision mirrors the middleware: a public operation takes anyone, the others go to
// the caller's gate.
func callerDecision(op *huma.Operation, c accessCaller) string {
	if public, _ := op.Metadata["public"].(bool); public {
		return accessAllowed
	}
	if status, code := c.gate(op, mutates(op.Method)); status != 0 {
		return code
	}
	return accessAllowed
}

// decisionDiffs names each operation whose line changed, came or went, with its decisions.
func decisionDiffs(want, got string) []string {
	wantLines, gotLines := decisionLines(want), decisionLines(got)
	var out []string
	for id, line := range gotLines {
		switch prev, ok := wantLines[id]; {
		case !ok:
			out = append(out, "new operation "+id+": "+line)
		case prev != line:
			out = append(out, id+": was "+prev+", now "+line)
		}
	}
	for id, line := range wantLines {
		if _, ok := gotLines[id]; !ok {
			out = append(out, "operation "+id+" is gone: was "+line)
		}
	}
	slices.Sort(out)
	return out
}

// decisionLines maps an operationId to its decisions, each named by its caller.
func decisionLines(snapshot string) map[string]string {
	out := map[string]string{}
	var callers []string
	for line := range strings.Lines(snapshot) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		switch {
		case strings.HasPrefix(line, "#") || len(fields) < 2:
		case callers == nil:
			callers = fields[1:]
		default:
			named := make([]string, 0, len(fields)-1)
			for i, d := range fields[1:] {
				named = append(named, callerName(callers, i)+"="+d)
			}
			out[fields[0]] = strings.Join(named, " ")
		}
	}
	return out
}

func callerName(callers []string, i int) string {
	if i < len(callers) {
		return callers[i]
	}
	return "?"
}
