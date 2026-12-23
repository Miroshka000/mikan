package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
)

// Each addon whose names led to the servers of the panel has a notice of its own.
func TestAdminHearsOfClosedNames(t *testing.T) {
	l := newTrustLab(t, silentTelegram)
	l.queueNotices()
	l.p.tellAdminOfClosedNames(context.Background(), []egress.ClosedName{{IID: "shop", Host: "b.example.com"}, {IID: "crm", Host: "api.acme.dev"},
		{IID: "shop", Host: "a.example.com"}})
	day := itoa(egress.Day(l.now))
	want := []string{"notice/addon-closed-name/crm/" + day + "/api.acme.dev", "notice/addon-closed-name/shop/" + day + "/a.example.com"}
	var got []string
	for deadline := time.Now().Add(10 * time.Second); len(got) < len(want) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got = l.queued("addon-closed-name/")
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("told of %q, want %q", got, want)
	}
}

// The hosts are the proxy's word: a message lists as many as an addon may have, and none can bring tags.
func TestClosedNamesText(t *testing.T) {
	var hosts []string
	for i := range closedNamesShown + 2 {
		hosts = append(hosts, fmt.Sprintf("<h%d>", i))
	}
	for lang, more := range map[string]string{"ru": "и ещё 2\n", "en": "and 2 more\n"} {
		got := closedNamesText(lang, "crm", hosts)
		if strings.Count(got, "<code>") != closedNamesShown || strings.Contains(got, "<h") || !strings.Contains(got, more) {
			t.Errorf("%s: %s", lang, got)
		}
		if one := closedNamesText(lang, "crm", hosts[:1]); !strings.Contains(one, "crm\n<code>&lt;h0&gt;</code>\nDNS") {
			t.Errorf("%s: %s", lang, one)
		}
	}
}
