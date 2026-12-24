package v3store

import (
	"context"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// EndFormer ends what the installation iid has by the key of its publisher, as a version signed with another
// key takes its place by the word of the admin (§2.6): all a removal deletes at once (Remove), the secrets
// among it, but the values of its form that carry leaves. The KV and the handles stay, as they are the
// installation's. The caller writes the new grant in q, and runs AfterStop once q commits.
func (s *Grants) EndFormer(ctx context.Context, q *db.Queries, iid string, carry func(values map[string]any) map[string]any) error {
	saved, err := savedSettings(ctx, q, iid)
	if err != nil {
		return err
	}
	if _, _, err := dropInstallTokens(ctx, q, iid); err != nil {
		return err
	}
	if err := q.DeleteAddonInstallData(ctx, iid); err != nil {
		return fmt.Errorf("v3store: delete what %q had by the key before: %w", iid, err)
	}
	values := carry(saved.Values)
	if len(values) == 0 {
		return nil
	}
	// Of the first grant under the key: nobody has asked the new build about the values yet, and a way of
	// paying is off until the admin has entered its keys.
	return putSettings(ctx, q, iid, v3auth.SavedSettings{Rev: saved.Rev, Values: values, GrantRev: 1, Verified: v3auth.VerifiedUnchecked,
		SavedAt: time.Unix(s.now().Unix(), 0)}, 0)
}
