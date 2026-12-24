package v3migrate

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"mikan/internal/panel/store/db"
)

const outcomeReplaced = "replaced" // a version of v3 took the place of the addon since

// standing is how far the move is by the database.
type standing struct {
	// runs are those there were, by the id of the plan.
	runs map[string]runStanding
	rows []db.ListAddonMovesRow // one for each addon a run has a row of
	// traces: an addon of v1 or v2 left something no run has a row of.
	traces bool
}

type runStanding struct {
	startedAt int64
	finished  bool
}

func (m *Mover) stand(ctx context.Context) (standing, error) {
	rows, err := m.d.Store.Q.ListAddonMoves(ctx)
	if err != nil {
		return standing{}, fmt.Errorf("v3migrate: how far the move is: %w", err)
	}
	s := standing{runs: map[string]runStanding{}}
	for _, r := range rows {
		s.runs[r.RunID] = runStanding{startedAt: r.StartedAt, finished: r.Finished}
		if r.Iid != "" {
			s.rows = append(s.rows, r)
		}
	}
	traces, err := m.Traces(ctx)
	s.traces = len(traces) > 0
	return s, err
}

// incomplete: an addon of before v3 has something in the panel, and its move was not tried yet.
func (s standing) incomplete() bool {
	return s.traces || slices.ContainsFunc(s.rows, func(r db.ListAddonMovesRow) bool { return r.Outcome == outcomePending })
}

// open: there is something to do, for which it takes a plan.
func (s standing) open() bool {
	return s.incomplete() || len(s.failed()) > 0 || s.unfinished()
}

// unfinished: a run has something left to do besides what failed.
func (s standing) unfinished() bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(s.runs)), func(r runStanding) bool { return !r.finished })
}

// failed are the codes of the addons that did not go over, by iid.
func (s standing) failed() map[string]string {
	out := map[string]string{}
	for _, r := range s.rows {
		if r.Outcome == string(OutcomeFailed) {
			out[r.Iid] = r.Code
		}
	}
	return out
}

// failedBesides are those of failed that are of other runs than run.
func (s standing) failedBesides(run string) map[string]string {
	out := s.failed()
	for _, r := range s.rows {
		if r.RunID == run {
			delete(out, r.Iid)
		}
	}
	return out
}

// installs are what the mark tells the host of each addon. The settings of an adapter that is gone are of
// nothing the host has. An addon a version of v3 took the place of since has gone over as far as the host
// is concerned, and of one the admin removed since nothing is to run.
func (s standing) installs() map[string]StatusInstall {
	out := map[string]StatusInstall{}
	for _, r := range s.rows {
		switch r.Outcome {
		case outcomePending, outcomeLeftover:
		case outcomeReplaced:
			out[r.Iid] = StatusInstall{Outcome: OutcomeMoved}
		case outcomeRemoved:
			out[r.Iid] = StatusInstall{Outcome: OutcomeStopped}
		default:
			out[r.Iid] = StatusInstall{Outcome: Outcome(r.Outcome), Code: r.Code}
		}
	}
	return out
}

// unscanned are the addons whose KV was not searched for the panel's credentials.
func (s standing) unscanned() []string {
	var out []string
	for _, r := range s.rows {
		if r.Unscanned {
			out = append(out, r.Iid)
		}
	}
	return out
}

// Told is what the admin is told of a run once it is over.
type Told struct {
	Run string
	// Moved went over and run, Waiting went over and wait for his consent, and Stopped wait for a version
	// of v3.
	Moved, Waiting, Stopped []string
	// Failed are why the others did not go over (Code), by iid.
	Failed map[string]string
	// Keys is how many live keys of the API the data of the addons held that wait for his decision.
	Keys int64
}

// told is what became of the addons of run.
func (s standing) told(run string) Told {
	t := Told{Run: run, Failed: map[string]string{}}
	for _, r := range s.rows {
		if r.RunID != run {
			continue
		}
		switch r.Outcome {
		case string(OutcomeMoved):
			t.Moved = append(t.Moved, r.Iid)
		case string(OutcomePendingConsent):
			t.Waiting = append(t.Waiting, r.Iid)
		case string(OutcomeStopped):
			t.Stopped = append(t.Stopped, r.Iid)
		case string(OutcomeFailed):
			t.Failed[r.Iid] = r.Code
		}
	}
	return t
}

// news: it says something the admin has not heard, when those of before had failed already.
func (t Told) news(before map[string]string) bool {
	return len(t.Moved)+len(t.Waiting)+len(t.Stopped) > 0 || !maps.Equal(t.Failed, before) && len(t.Failed) > 0
}

// here: the cause of code is of this server, so the same plan may bring the addon over at the next try. What
// the plan itself is wrong in takes another plan.
func here(code string) bool {
	return code == CodeInternal || code == CodeSecretsUnavailable || code == CodeIIDTaken
}

// byPlan is the first of failed that a new plan alone can mend, "" for none.
func byPlan(failed map[string]string) string {
	for _, iid := range slices.Sorted(maps.Keys(failed)) {
		if code := failed[iid]; !here(code) {
			return code
		}
	}
	return ""
}
