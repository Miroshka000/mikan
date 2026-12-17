package addonkv

import (
	"context"

	"mikan/internal/panel/settings"
)

// LimitKey is the setting of how many MiB one namespace may keep: absent is DefaultMiB, 0 no
// bound at all (the admin's choice, made past a warning: an addon that writes without end then
// fills the server's disk, and big stores bloat every backup).
const LimitKey = "addons.kv_limit_mib"

// DefaultMiB is far more than a bot keeps, and small enough for the backups.
const DefaultMiB = 256

// LimitMiB is how many MiB one namespace may keep: the admin's setting, DefaultMiB without
// one. unlimited is the setting at 0, and then mib is 0. On an error it answers the default
// along with it.
func LimitMiB(ctx context.Context, set *settings.Settings) (mib int64, unlimited bool, err error) {
	v, ok, err := settings.Get[int64](ctx, set, LimitKey)
	switch {
	case err != nil || !ok || v < 0:
		return DefaultMiB, false, err
	case v == 0:
		return 0, true, nil
	}
	return v, false, nil
}

// quota is how many bytes one namespace may keep; 0: no bound.
func (s *Store) quota(ctx context.Context) (int64, error) {
	mib, _, err := LimitMiB(ctx, s.set)
	if err != nil {
		return 0, err
	}
	return mib << 20, nil
}
