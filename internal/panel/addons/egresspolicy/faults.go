package egresspolicy

import (
	"log/slog"
	"maps"
	"slices"
)

// faults are what is wrong with the policy, each by what it is about. The policy is made every few
// seconds, so the log has each once when it comes and once when it is gone.
type faults map[string]string

// notes remember what the log has been told.
type notes struct {
	log  *slog.Logger
	told faults
}

// tell logs what is news in now.
func (n *notes) tell(now faults) {
	for _, about := range slices.Sorted(maps.Keys(now)) {
		if _, known := n.told[about]; !known {
			n.log.Warn("addons v3: egress", "about", about, "err", now[about])
		}
	}
	for _, about := range slices.Sorted(maps.Keys(n.told)) {
		if _, still := now[about]; !still {
			n.log.Info("addons v3: egress is in order again", "about", about)
		}
	}
	n.told = now
}
