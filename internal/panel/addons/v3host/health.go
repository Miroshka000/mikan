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
// (§12.4). It finds nothing wrong with one it tells nothing of, the admin's own process among them, and
// its word counts for HealthStale: a host that is away says nothing of now.
func (r *Reader) Degraded(iid string) []inbox.DegradedReason {
	h := r.said.Load().health
	if h == nil || time.Since(h.At) > HealthStale {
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
	return reasons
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
