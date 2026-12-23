package addon

import (
	"context"
	"sync/atomic"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/layer"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

// settingsStore keeps the settings in force. They are read once and then after each change, which
// the panel tells by settings.changed.
type settingsStore struct {
	client *api.Client
	form   *manifest.Settings
	any    bool // the addon has a form or secrets: there is something to read

	reading chan struct{} // holds one: whoever reads them
	changes atomic.Int64  // how many times they were forgotten
	last    atomic.Pointer[savedSettings]
}

type savedSettings struct {
	*layer.SavedSettings
	change int64 // of changes, when the reading began
}

func newSettingsStore(m *manifest.Manifest, c *api.Client) *settingsStore {
	return &settingsStore{client: c, form: m.Settings, any: hasForm(m), reading: make(chan struct{}, 1)}
}

// forget has the next handler read the settings anew.
func (s *settingsStore) forget() { s.changes.Add(1) }

// load is the settings in force as they are now, for one handler: they do not change under it.
func (s *settingsStore) load(ctx context.Context) (settings.Values, error) {
	if !s.any {
		return settings.Values{}, nil
	}
	select {
	case s.reading <- struct{}{}:
		defer func() { <-s.reading }()
	case <-ctx.Done():
		return settings.Values{}, ctx.Err()
	}
	saved := s.last.Load()
	// A reading that began before a change may have missed it.
	if change := s.changes.Load(); saved == nil || saved.change != change {
		values, err := layer.LoadSettings(ctx, s.client)
		if err != nil {
			return settings.Values{}, err
		}
		saved = &savedSettings{values, change}
		s.last.Store(saved)
	}
	return settings.New(s.form, func() *layer.SavedSettings { return saved.SavedSettings }), nil
}

// current is the settings in force whenever they are looked at.
func (s *settingsStore) current() settings.Values {
	return settings.New(s.form, func() *layer.SavedSettings {
		if saved := s.last.Load(); saved != nil {
			return saved.SavedSettings
		}
		return nil
	})
}
