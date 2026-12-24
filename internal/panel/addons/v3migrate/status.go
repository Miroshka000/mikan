package v3migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/fsutil"
)

// State is how far the move is.
type State string

// The values of State.
const (
	// StateNeedPlan: the panel waits for a plan. It has traces of protocols 1 and 2 and no plan, or the one
	// there was is of no use.
	StateNeedPlan State = "need_plan"
	// StateDone: want.json has every addon that went over.
	StateDone State = "done"
)

// Outcome is what became of an addon.
type Outcome string

// The values of Outcome.
const (
	OutcomeMoved          Outcome = "moved"
	OutcomePendingConsent Outcome = "pending_consent" // it went over and does not run before the admin approves it
	OutcomeStopped        Outcome = "stopped"
	OutcomeFailed         Outcome = "failed" // the next try, or the next plan, may bring it over
)

// Status is the mark of the move (status.json): the host waits for it before it takes the containers of
// protocols 1 and 2 away and starts those of 3.
type Status struct {
	Format int   `json:"format" strict:"required"`
	State  State `json:"state" strict:"required"`
	// PlanID is the plan that was carried out. With StateNeedPlan it is the one of no use, "" when there
	// was none or it did not read.
	PlanID string `json:"plan_id,omitempty"`
	// At is when the mark was made, in unix milliseconds.
	At int64 `json:"at" strict:"required"`
	// WantGen is the gen of the first want.json with all that went over; StateDone alone has it.
	WantGen int64 `json:"want_gen,omitempty"`
	// Code is why the plan is of no use; StateNeedPlan alone has it.
	Code string `json:"code,omitempty"`
	// Installs are the addons of the plan and those only the database knew, by iid; StateDone alone has
	// them.
	Installs map[string]StatusInstall `json:"installs,omitempty"`
}

// StatusInstall is what became of one addon.
type StatusInstall struct {
	Outcome Outcome `json:"outcome" strict:"required"`
	// Code is why it failed; no other outcome has one.
	Code string `json:"code,omitempty"`
}

// WriteStatus puts the mark in dir, addons/ of the panel's data directory. It sets Format by itself.
func WriteStatus(dir string, s Status) error {
	s.Format = contractFormat
	if err := s.check(); err != nil {
		return fmt.Errorf("v3migrate: %s: %w", StatusFile, err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("v3migrate: %s: %w", StatusFile, err)
	}
	if len(data) > statusMaxBytes {
		return fmt.Errorf("v3migrate: %s would be of %d bytes, and the host reads %d at most", StatusFile, len(data), statusMaxBytes)
	}
	path := at(dir, StatusFile)
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return fmt.Errorf("v3migrate: %w", err)
	}
	if err := fsutil.WriteFileAtomic(path, data, fileMode); err != nil {
		return fmt.Errorf("v3migrate: write %s: %w", StatusFile, err)
	}
	return nil
}

// readStatus is the mark in dir as the host reads it, fs.ErrNotExist while there is none.
func readStatus(dir string) (Status, error) {
	data, err := readFile(at(dir, StatusFile), statusMaxBytes)
	if err != nil {
		return Status{}, fmt.Errorf("v3migrate: %w", err)
	}
	return parseStatus(data)
}

func parseStatus(data []byte) (Status, error) {
	var s Status
	if err := addontrust.DecodeStrict(data, statusMaxBytes, &s); err != nil {
		return Status{}, fmt.Errorf("v3migrate: %s: %w", StatusFile, err)
	}
	return s, s.check()
}

func (s Status) check() error {
	var c checker
	done := s.State == StateDone
	c.hold(s.Format == contractFormat, "/format", strconv.Itoa(contractFormat))
	c.hold(done || s.State == StateNeedPlan, "/state", "a state")
	c.hold(formPlanID.MatchString(s.PlanID) || !done && s.PlanID == "", "/plan_id", "the id of a plan")
	c.hold(s.At > 0, "/at", "a time in unix milliseconds")
	c.hold(s.WantGen > 0 == done && s.WantGen >= 0, "/want_gen", "the gen of a want.json, with done alone")
	c.hold(s.Code == "" || !done && formCode.MatchString(s.Code), "/code", "a code, with need_plan alone")
	c.hold(done || len(s.Installs) == 0, "/installs", "none before the move is done")
	for iid, in := range s.Installs {
		in.check(&c, iid)
	}
	return c.err
}

func (in StatusInstall) check(c *checker, iid string) {
	at := "/installs/" + iid
	failed := in.Outcome == OutcomeFailed
	c.iid(iid, at)
	c.hold(failed || slices.Contains([]Outcome{OutcomeMoved, OutcomePendingConsent, OutcomeStopped}, in.Outcome), at+"/outcome", "an outcome")
	c.hold(in.Code == "" && !failed || failed && formCode.MatchString(in.Code), at+"/code", "a code, with failed alone")
}
