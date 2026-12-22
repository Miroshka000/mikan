package v3store

import (
	"context"
	"fmt"

	"mikan/internal/panel/store/db"
)

// FollowHostEpochs brings the approved updates in line with a host that numbers the epochs anew
// (§5.1, §11.5), as one that lost its state or another server does. runtimes is how the host runs
// its installations now, by iid (HostTable.Snapshot). An update of the very image that runs was
// approved in the epoch the host reported then (Grants.Approve), and by a host that names no
// manifest it would wait until the new numbering outgrows that one (v3auth.Install.RunsNext).
// Every process of the new numbering started after the approval, so the update becomes one of the
// epoch before the reported one. The caller runs it after the table changed: an approval that read
// the epoch before the change and commits after this call waits for the next change, the start of
// its own build at the latest.
func (s *Grants) FollowHostEpochs(ctx context.Context, q *db.Queries, runtimes map[string]HostRuntime) error {
	var reported db.LowerAddonApprovedEpochsParams
	for iid, rt := range runtimes {
		if rt.Epoch > 0 { // none: the host runs no process of it
			reported.Iids, reported.Epochs = append(reported.Iids, iid), append(reported.Epochs, rt.Epoch)
		}
	}
	if len(reported.Iids) == 0 {
		return nil
	}
	if _, err := q.LowerAddonApprovedEpochs(ctx, reported); err != nil {
		return fmt.Errorf("v3store: the epochs of the approved updates: %w", err)
	}
	return nil
}
