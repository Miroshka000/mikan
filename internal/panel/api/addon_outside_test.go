package api

import (
	"context"
	"io/fs"
	"slices"
	"sync"
	"testing"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
)

// addonOutside is what the admin's changes of addons v3 reach outside the database: the host, the
// inbox and the addon itself. It records what each was asked, in order, and answers what a test says;
// a revocation and a wake reach the inbox of the world too.
type addonOutside struct {
	inbox   *inbox.Dispatcher
	control *inbox.Control
	mu      sync.Mutex
	calls   []string
	healths map[string]inbox.Health
	fetches v3auth.FetchCanceler // nil: the world makes no requests of net/fetch
	last    map[string]v3host.Last
	builds  outsideBuilds
	// applyErr, stopErr and controlErr are the answers of the host to Apply and to Stop and of the addon.
	applyErr, stopErr, controlErr error
	// onApply runs while the host is asked to run a build, onStop while the addon is asked to stop.
	onApply, onStop func()
}

func (o *addonOutside) hooks() v3auth.Hooks {
	return v3auth.Hooks{Inbox: outsideInbox{o}, Fetches: outsideFetches{o}, Host: outsideHost{o}}
}

func (o *addonOutside) installs() AddonInstalls {
	return AddonInstalls{Host: outsideHost{o}, Health: o, Control: outsideControl{o}, Builds: &o.builds, Last: func(iid string) (v3host.Last, bool) {
		o.mu.Lock()
		defer o.mu.Unlock()
		last, ok := o.last[iid]
		return last, ok
	}}
}

func (o *addonOutside) record(call string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, call)
}

// asked is what was asked since the last look.
func (o *addonOutside) asked() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	calls := o.calls
	o.calls = nil
	return calls
}

// wantStopped fails unless since the last look the installation's polls were let go and the host was
// asked to stop it, once each, and nothing else.
func (o *addonOutside) wantStopped(t *testing.T) {
	t.Helper()
	if calls := o.asked(); !slices.Equal(calls, []string{"inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
		t.Errorf("told outside the database: %q", calls)
	}
}

// HealthList implements AddonHealths.
func (o *addonOutside) HealthList(_ context.Context, iids []string) (map[string]inbox.Health, error) {
	o.record("health.List")
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[string]inbox.Health{}
	for iid, health := range o.healths {
		if slices.Contains(iids, iid) {
			out[iid] = health
		}
	}
	return out, nil
}

// outsideBuilds are the images built on the server, each with its manifest, "" for one that does not read.
type outsideBuilds struct {
	records   []v3host.Build
	manifests map[string]string
}

func (b *outsideBuilds) Builds() []v3host.Build { return b.records }

func (b *outsideBuilds) BuiltManifest(imageID string) (string, error) {
	if m := b.manifests[imageID]; m != "" {
		return m, nil
	}
	return "", fs.ErrNotExist
}

func (b *outsideBuilds) Build(imageID string) (v3host.Build, bool) {
	i := slices.IndexFunc(b.records, func(r v3host.Build) bool { return r.ImageID == imageID })
	if i < 0 {
		return v3host.Build{}, false
	}
	return b.records[i], true
}

type outsideInbox struct{ *addonOutside }

func (o outsideInbox) Revoke(iid string) {
	o.record("inbox.Revoke " + iid)
	o.inbox.Revoke(iid)
}

type outsideFetches struct{ *addonOutside }

func (o outsideFetches) Cancel(iid string) {
	if o.fetches != nil {
		o.fetches.Cancel(iid)
	}
}

type outsideHost struct{ *addonOutside }

func (o outsideHost) Apply(_ context.Context, a v3auth.HostApply) error {
	o.record("host.Apply " + a.IID + " " + a.Version)
	if o.onApply != nil {
		o.onApply()
	}
	return o.applyErr
}

func (o outsideHost) Retract(_ context.Context, iid string) error {
	o.record("host.Retract " + iid)
	return nil
}

func (o outsideHost) GrantsChanged() { o.record("host.GrantsChanged") }

func (o outsideHost) Stop(_ context.Context, iid string) error {
	o.record("host.Stop " + iid)
	return o.stopErr
}

type outsideControl struct{ *addonOutside }

func (o outsideControl) Stop(_ context.Context, iid string, reason inbox.StopReason) error {
	o.record("addon.Stop " + iid + " " + string(reason))
	if o.onStop != nil {
		o.onStop()
	}
	return o.controlErr
}

func (o outsideControl) Wake() {
	o.record("addon.Wake")
	o.control.Wake()
}
