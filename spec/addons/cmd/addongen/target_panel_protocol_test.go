package main

import (
	"slices"
	"testing"

	addonspec "mikan/spec/addons"
)

// A lane's id is a number or a string; a typo such as strng would quietly read as a string.
func TestWriteInboxRefusesAnUnknownLaneID(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	lane := c.Inbox.Lanes.Items["control"]
	lane.ID = "strng"
	c.Inbox.Lanes.Items["control"] = lane
	if err := (&panelWriter{}).writeInbox(c.Inbox); err == nil {
		t.Error("lane control with id strng: no error")
	}
}

// A panel of minor 3.N serves every minor from 3.0: 3.x only adds.
func TestPanelAPIVersions(t *testing.T) {
	for minor, want := range map[string][]string{
		"3.0": {"3.0"},
		"3.2": {"3.0", "3.1", "3.2"},
	} {
		got, err := panelAPIVersions(minor)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v (%v), want %v", minor, got, err, want)
		}
	}
	for _, bad := range []string{"3", "3.0.1", "v3.0", ""} {
		if _, err := panelAPIVersions(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// Rust source takes what Go quotes only for printable ASCII and newlines.
func TestRustString(t *testing.T) {
	got, err := rustString("mikan catalog index v3\n")
	if err != nil || got != `"mikan catalog index v3\n"` {
		t.Errorf("context: %s (%v)", got, err)
	}
	for _, bad := range []string{"tab\there", "ключ", "nul\x00"} {
		if _, err := rustString(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
