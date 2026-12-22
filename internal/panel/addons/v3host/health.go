package v3host

import (
	"encoding/json"
	"maps"
	"time"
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
