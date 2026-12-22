package main

import (
	"net/http"
	"slices"
	"testing"

	addonspec "mikan/spec/addons"
)

// mutatesContract is the contract with operations a test may change.
func mutatesContract(t *testing.T) *addonspec.Contract {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A scope reads alone when nothing of the contract changes anything by it: a preview by POST, which
// takes no Idempotency-Key, changes nothing. A change may be of the panel's operations, of those
// v3 adds for addons, or a message of the bot. What the contract has no work for yet is a change
// unless it is a read by its name.
func TestReadingScopes(t *testing.T) {
	reading, err := readingScopes(mutatesContract(t))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(reading) {
		t.Errorf("not in order: %v", reading)
	}
	for scope, want := range map[string]bool{
		"users:read": true, "nodes:read": true,
		"service:read": true, "users.link:read": true, // telegram-preview, user-sub-preview
		"events.users:read": true, // no operation: the events lane
		"users:write":       false, "org:write": false, "users:delete": false,
		"nodes.check:run": false,                       // spends checks_per_day and, at a speed test, the node's traffic
		"accounts:act":    false, "alerts:send": false, // addon_api.yaml
		"bot:holder": false, "bot:chats": false, // bot_methods.yaml: the only operation of bot:chats is a GET
		"users:annotate": false, "balance:credit": false, "storage:series": false, // no operation yet
	} {
		if got := slices.Contains(reading, scope); got != want {
			t.Errorf("%s reads alone: %t, want %t", scope, got, want)
		}
	}
}

// Whatever file of the contract brings a change of a scope that read alone, the scope reads alone no
// more, and without the messages of the bot bot:chats does.
func TestReadingScopesGoByEveryFile(t *testing.T) {
	change := addonspec.Operation{Op: "x", Method: http.MethodPut, Path: "/api/v1/x", Scope: "service:read", Idempotency: "required"}
	for name, tc := range map[string]struct {
		scope string
		edit  func(c *addonspec.Contract)
		reads bool
	}{
		"operations": {"service:read", func(c *addonspec.Contract) {
			c.Operations[0].Operations = append(c.Operations[0].Operations, change)
		}, false},
		"addon_api.yaml": {"service:read", func(c *addonspec.Contract) {
			c.AddonAPI.Areas[0].Operations = append(c.AddonAPI.Areas[0].Operations, addonspec.AddonAPIOperation{Op: change.Op, Method: change.Method,
				Path: change.Path, Scope: change.Scope, Idempotency: change.Idempotency})
		}, false},
		"bot_methods.yaml": {"bot:chats", func(c *addonspec.Contract) {
			for name, m := range c.BotMethods.Methods.Items {
				m.Message = false
				c.BotMethods.Methods.Items[name] = m
			}
		}, true},
	} {
		c := mutatesContract(t)
		if reading, err := readingScopes(c); err != nil || slices.Contains(reading, tc.scope) == tc.reads {
			t.Fatalf("%s: %s reads alone before the edit: %t, %v", name, tc.scope, !tc.reads, err)
		}
		tc.edit(c)
		if reading, err := readingScopes(c); err != nil || slices.Contains(reading, tc.scope) != tc.reads {
			t.Errorf("%s: %s reads alone: %t, %v; want %t", name, tc.scope, !tc.reads, err, tc.reads)
		}
	}
}

// A scope scopes.yaml has not is a mistake of the file that names it.
func TestReadingScopesOfAnUnknownScope(t *testing.T) {
	c := mutatesContract(t)
	c.Operations[0].Operations = append(c.Operations[0].Operations, addonspec.Operation{Op: "x", Method: http.MethodGet, Path: "/api/v1/x", Scope: "users:peek"})
	if reading, err := readingScopes(c); err == nil {
		t.Errorf("users:peek is taken: %v", reading)
	}
}
