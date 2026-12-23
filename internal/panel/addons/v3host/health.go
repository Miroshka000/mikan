package v3host

import (
	"encoding/json"
	"maps"
	"time"

	"mikan/internal/panel/addons/inbox"
)

// HealthReport is health.json as the panel reads it, each container by itself. One taken longer than
// HealthStale ago says nothing of now.
type HealthReport struct {
	At       time.Time
	Net      HealthNet
	Installs map[string]HealthInstall
}

// clone is a copy the caller may change.
func (h HealthReport) clone() HealthReport {
	h.Installs = maps.Clone(h.Installs)
	return h
}

// Degraded is what the host finds wrong with the container of iid (inbox.HostHealth): that it was
// started over DegradedRestarts times or more in the last ten minutes, or ran out of memory in them
// (§12.4), or that it is stopped for want of the bridge's isolation. It finds nothing wrong with one it
// tells nothing of, the admin's own process among them, and its word counts for HealthStale: a host that
// is away says nothing of now.
func (r *Reader) Degraded(iid string) []inbox.DegradedReason {
	said := r.said.Load()
	h := said.freshHealth()
	if h == nil {
		return nil
	}
	var reasons []inbox.DegradedReason
	in := h.Installs[iid]
	if in.Restarts10m >= DegradedRestarts {
		reasons = append(reasons, inbox.DegradedRestarts)
	}
	if in.OOM10m > 0 {
		reasons = append(reasons, inbox.DegradedMemory)
	}
	if h.cutOff(iid, said.state) {
		reasons = append(reasons, inbox.DegradedIsolation)
	}
	return reasons
}

// freshHealth is the health the host told of last, nil when that says nothing of now.
func (s *hostSaid) freshHealth() *HealthReport {
	if s.health == nil || time.Since(s.health.At) > HealthStale {
		return nil
	}
	return s.health
}

// cutOff: the container of iid is to run by the state, and the host has stopped it as the tables of the
// bridge are gone. Where it could put them back, which HealthNet tells of as well, the containers run on.
func (h *HealthReport) cutOff(iid string, state hostState) bool {
	return !h.Net.OK && state.toRun(iid) && h.Installs[iid].Status == StatusStopped
}

// isolationLost: the host has stopped the containers for want of the bridge's isolation. known is false
// when h does not tell: no container is to run, or the host could not ask Docker for any.
func (h *HealthReport) isolationLost(state hostState) (lost, known bool) {
	known = h.Net.OK
	for iid, in := range h.Installs {
		if h.cutOff(iid, state) {
			return true, true
		}
		known = known || in.Status == StatusRunning
	}
	return false, known
}

// parseHealth reads health.json and passes over the containers whose entry does not read.
func parseHealth(data []byte) (*HealthReport, []fault, error) {
	var file Health
	if err := decode(data, HealthMaxBytes, &file); err != nil {
		return nil, nil, err
	}
	if err := checkFormat(file.Format); err != nil {
		return nil, nil, err
	}
	report := &HealthReport{At: time.UnixMilli(file.At), Net: file.Net, Installs: make(map[string]HealthInstall, len(file.Installs))}
	var faults []fault
	for iid, raw := range file.Installs {
		var in HealthInstall
		if err := json.Unmarshal(raw, &in); err != nil {
			faults = append(faults, fault{iid, err})
			continue
		}
		report.Installs[iid] = in
	}
	return report, faults, nil
}
