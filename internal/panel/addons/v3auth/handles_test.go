package v3auth

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

func TestAccountHandle(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	form := regexp.MustCompile(c.Events.Types.Items["handle"].Pattern)
	key, other := bytes.Repeat([]byte{1}, HandleKeyBytes), bytes.Repeat([]byte{2}, HandleKeyBytes)
	seen := map[string]bool{}
	for _, tg := range []int64{1, 555, 5550123, -1, 1 << 62} {
		h := AccountHandle(key, tg)
		if !form.MatchString(h) || !IsAccountHandle(h) {
			t.Errorf("the handle of %d is %q, which is not %s of events.yaml", tg, h, form)
		}
		if h != AccountHandle(key, tg) {
			t.Errorf("the handle of %d changes", tg)
		}
		if h == AccountHandle(other, tg) {
			t.Errorf("two installations have one handle of %d", tg)
		}
		if seen[h] {
			t.Errorf("two accounts have the handle %s", h)
		}
		seen[h] = true
	}
	// A golden one: a handle the panel gave must still stand for its account after an update.
	if got, want := AccountHandle(key, 5550123), "acc_C7IORDRVP6ZROWKNTS3O"; got != want {
		t.Errorf("the handle of 5550123 is %s, want %s", got, want)
	}
}

// One number of an account, an admin and a support access has three handles, each installation its
// own, and the addon tells the first two apart by their form (§8.6).
func TestHandlesOfThoseWhoOpenPages(t *testing.T) {
	key, other := bytes.Repeat([]byte{1}, HandleKeyBytes), bytes.Repeat([]byte{2}, HandleKeyBytes)
	form := regexp.MustCompile(`^adm_[A-Z2-7]{20}$`)
	seen := map[string]string{AccountPrefix: strings.TrimPrefix(AccountHandle(key, 1), AccountPrefix)}
	for name, of := range map[string]func([]byte, int64) string{"admin": AdminHandle, "operator": OperatorHandle} {
		h := of(key, 1)
		if !form.MatchString(h) || h != of(key, 1) || h == of(key, 2) || h == of(other, 1) || IsAccountHandle(h) {
			t.Errorf("the handle of the %s is %s", name, h)
		}
		seen[name] = strings.TrimPrefix(h, AdminPrefix)
	}
	if seen["admin"] == seen["operator"] || seen["admin"] == seen[AccountPrefix] || seen["operator"] == seen[AccountPrefix] {
		t.Errorf("one handle of two: %v", seen)
	}
}

// A device has one handle in an installation and another in the next; the place of the apps without an
// id has none.
func TestDeviceHandle(t *testing.T) {
	key, other := bytes.Repeat([]byte{1}, HandleKeyBytes), bytes.Repeat([]byte{2}, HandleKeyBytes)
	h := DeviceHandle(key, "phone")
	if !isHandle(h, DevicePrefix) || h != DeviceHandle(key, "phone") || h == DeviceHandle(key, "laptop") || h == DeviceHandle(other, "phone") {
		t.Errorf("the handle of the device is %s", h)
	}
	if got := DeviceHandle(key, ""); got != "" {
		t.Errorf("the handle of no device is %s", got)
	}
}

func TestIsAccountHandle(t *testing.T) {
	good := AccountPrefix + strings.Repeat("A", 18) + "27"
	if !IsAccountHandle(good) {
		t.Fatalf("%s is refused", good)
	}
	for _, bad := range []string{"", "acc_", "tg:555", "555", good[:len(good)-1], good + "A", strings.ToLower(good), "itx_" + good[4:],
		good[:len(good)-1] + "1", good[:len(good)-1] + "/", " " + good} {
		if IsAccountHandle(bad) {
			t.Errorf("%q passes for a handle", bad)
		}
	}
}

func TestNewHandleKey(t *testing.T) {
	a, b := NewHandleKey(), NewHandleKey()
	if len(a) != HandleKeyBytes || bytes.Equal(a, b) {
		t.Errorf("keys %x and %x", a, b)
	}
}

// An interaction is a credential of its prefix and length, the same whenever it is made of the same,
// and another one for whatever differs.
func TestInteractionToken(t *testing.T) {
	key, other := bytes.Repeat([]byte{1}, HandleKeyBytes), bytes.Repeat([]byte{2}, HandleKeyBytes)
	of := InteractionToken(key, InteractionBot, "7", 555)
	if len(of) != len(InteractionPrefix)+TokenChars || !strings.HasPrefix(of, InteractionPrefix) {
		t.Fatalf("%q is no interaction", of)
	}
	if again := InteractionToken(key, InteractionBot, "7", 555); again != of {
		t.Error("made again it is another one")
	}
	for name, another := range map[string]string{
		"key": InteractionToken(other, InteractionBot, "7", 555), "source": InteractionToken(key, InteractionNotice, "7", 555),
		"id": InteractionToken(key, InteractionBot, "8", 555), "account": InteractionToken(key, InteractionBot, "7", 556),
	} {
		if another == of {
			t.Errorf("another %s makes the same interaction", name)
		}
	}
}
