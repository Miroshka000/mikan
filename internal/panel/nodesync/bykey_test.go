package nodesync

import "testing"

// The panel shares a name behind a node's router only where the node tells the inbounds apart
// by key: not on a node known to be older than that. One that has not reported yet, one the
// panel does not run and a developer's build keep their setting.
func TestMayRouteByKey(t *testing.T) {
	for v, want := range map[string]bool{"0.5.2.0": false, "0.5.2.1-rc.11": false, "0.5.2.1-rc.12": true, "0.5.2.1": true, "0.5.3.0": true, "": true, "dev": true} {
		if got := mayRouteByKey(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
	m := &Manager{running: map[int64]*running{}}
	for id, v := range map[int64]string{1: "0.5.2.1-rc.11", 2: "0.5.2.1-rc.16", 3: "", 4: "dev"} {
		m.running[id] = &running{s: &Syncer{nodeVersion: v}}
	}
	for id, want := range map[int64]bool{1: false, 2: true, 3: true, 4: true, 5: true} {
		if got := m.MayRouteByKey(id); got != want {
			t.Errorf("node %d: %v, want %v", id, got, want)
		}
	}
}
