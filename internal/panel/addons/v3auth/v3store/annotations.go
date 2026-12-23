package v3store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// AnnotationsOf is what the installation iid put on the subscription userID; no other's is in it.
func AnnotationsOf(ctx context.Context, q *db.Queries, iid string, userID int64) (map[string]string, error) {
	rows, err := q.ListAddonAnnotations(ctx, db.ListAddonAnnotationsParams{Iid: iid, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("v3store: the annotations of %q on subscription %d: %w", iid, userID, err)
	}
	set := make(map[string]string, len(rows))
	for _, r := range rows {
		set[r.Key] = r.Value
	}
	return set, nil
}

// ReplaceAnnotations makes set, which spec.CheckAnnotations took, all iid has on the subscription. It
// runs in a SERIALIZABLE transaction (store.Tx): two at once leave one of the sets, not their sum.
func ReplaceAnnotations(ctx context.Context, q *db.Queries, iid string, userID int64, set map[string]string, now time.Time) error {
	keys := orEmpty(slices.Sorted(maps.Keys(set)))
	vals := make([]string, len(keys))
	for i, key := range keys {
		vals[i] = set[key]
	}
	if err := q.DropAddonAnnotationsExcept(ctx, db.DropAddonAnnotationsExceptParams{Iid: iid, UserID: userID, Keys: keys}); err != nil {
		return fmt.Errorf("v3store: drop annotations of %q on subscription %d: %w", iid, userID, err)
	}
	if len(keys) == 0 {
		return nil
	}
	if err := q.PutAddonAnnotations(ctx, db.PutAddonAnnotationsParams{Iid: iid, UserID: userID, At: now.Unix(), Keys: keys, Vals: vals}); err != nil {
		return fmt.Errorf("v3store: put annotations of %q on subscription %d: %w", iid, userID, err)
	}
	return nil
}

// carriedOf are the annotations of a segment of the installation iid as the queries compare them,
// <iid>:x.<ns>.<key>=<value>: no name has an equals sign, so no two of them read alike. Those another
// installation put do not count, one of the same publisher neither: it would open to this addon what
// it marks, and the consent of neither would tell so (К2 looks at the grant of one addon).
func carriedOf(iid string, seg v3auth.Segment) []string {
	out := make([]string, 0, len(seg.Annotations))
	for _, name := range slices.Sorted(maps.Keys(seg.Annotations)) {
		out = append(out, iid+":"+name+"="+seg.Annotations[name])
	}
	return out
}
