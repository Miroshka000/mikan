package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/descope/virtualwebauthn"
)

// browserSession is a browser of its own signed in: its client and its session's CSRF token.
type browserSession struct {
	c    *http.Client
	csrf string
}

// signInWithPasskey signs a browser of its own in with the key; the device's counter moves,
// as a real one's does.
func (h *harness) signInWithPasskey(dev virtualwebauthn.Authenticator, cred *virtualwebauthn.Credential) browserSession {
	h.t.Helper()
	cred.Counter++
	resp, body, c := h.passkeyLogin(passkeyRP, dev, *cred)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("passkey sign-in: %d %s", resp.StatusCode, body)
	}
	var me struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		h.t.Fatal(err)
	}
	return browserSession{c: c, csrf: me.CSRFToken}
}

// as sends a request of the admin API from b's session.
func (h *harness) as(b browserSession, method, path string, body any) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, h.ts.URL+"/"+adminPath+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-CSRF-Token", b.csrf)
	resp, err := b.c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

// passkeyList is the admin's passkeys as b's session sees them.
func (h *harness) passkeyList(b browserSession) []struct {
	ID      int64  `json:"id"`
	Current bool   `json:"current"`
	CredID  string `json:"credential_id"`
} {
	h.t.Helper()
	resp, body := h.as(b, http.MethodGet, "/api/v1/auth/passkeys", nil)
	var list []struct {
		ID      int64  `json:"id"`
		Current bool   `json:"current"`
		CredID  string `json:"credential_id"`
	}
	if err := json.Unmarshal(body, &list); err != nil || resp.StatusCode != http.StatusOK {
		h.t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	return list
}

// A deleted passkey takes the sessions it opened with it: the device it signed in keeps no
// way into the panel, while the sessions of the password stay. A new sign-in with it is
// refused as a key the panel does not have (passkey_unknown), which the login page tells the
// browser so it stops offering the key.
func TestDeletedPasskeyEndsItsSessions(t *testing.T) {
	h := passkeyHarness(t)
	if resp, body := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	desktop := browserSession{c: h.client, csrf: h.csrf}
	dev := adminDevice(virtualwebauthn.AuthenticatorOptions{})
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	if resp, body := h.addPasskey(passkeyRP, dev, cred); resp.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	phone := h.signInWithPasskey(dev, &cred)
	tablet := h.signInWithPasskey(dev, &cred)

	// The list says which key opened the session that asks, and names the key as the device does.
	if list := h.passkeyList(phone); len(list) != 1 || !list[0].Current || list[0].CredID == "" {
		t.Fatalf("the phone's list: %+v", list)
	}
	list := h.passkeyList(desktop)
	if len(list) != 1 || list[0].Current {
		t.Fatalf("the desktop's list: %+v", list)
	}

	if resp, body := h.as(desktop, http.MethodDelete, "/api/v1/auth/passkeys/"+jsonInt(list[0].ID), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	for name, b := range map[string]browserSession{"phone": phone, "tablet": tablet} {
		if resp, _ := h.as(b, http.MethodGet, "/api/v1/auth/me", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("the %s's session opened with the deleted key: %d, want 401", name, resp.StatusCode)
		}
	}
	if resp, _ := h.as(desktop, http.MethodGet, "/api/v1/auth/me", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("the password's session after the delete: %d", resp.StatusCode)
	}
	cred.Counter++
	if resp, body, _ := h.passkeyLogin(passkeyRP, dev, cred); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "passkey_unknown") {
		t.Fatalf("sign-in with the deleted key: %d %s", resp.StatusCode, body)
	}
}

// Deleting the key this session was opened with ends this session too.
func TestDeletingTheKeyOfThisSession(t *testing.T) {
	h := passkeyHarness(t)
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	dev := adminDevice(virtualwebauthn.AuthenticatorOptions{})
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	if resp, body := h.addPasskey(passkeyRP, dev, cred); resp.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	phone := h.signInWithPasskey(dev, &cred)
	list := h.passkeyList(phone)
	if resp, body := h.as(phone, http.MethodDelete, "/api/v1/auth/passkeys/"+jsonInt(list[0].ID), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	if resp, _ := h.as(phone, http.MethodGet, "/api/v1/auth/me", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the session of the deleted key: %d, want 401", resp.StatusCode)
	}
}

// A new password given from a session opened with a passkey keeps that session, though the
// passkeys go (revoke_keys): it has just given the password. Without revoke_keys the session
// still goes with its key.
func TestPasswordChangeFromAPasskeySession(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		h := passkeyHarness(t)
		if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
			t.Fatal("login")
		}
		dev := adminDevice(virtualwebauthn.AuthenticatorOptions{})
		cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
		if resp, body := h.addPasskey(passkeyRP, dev, cred); resp.StatusCode != http.StatusCreated {
			t.Fatalf("add: %d %s", resp.StatusCode, body)
		}
		phone := h.signInWithPasskey(dev, &cred)
		if resp, body := h.as(phone, http.MethodPost, "/api/v1/auth/password", map[string]any{"current": password, "new": "another-long-password", "revoke_keys": revoke}); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke=%v: change password: %d %s", revoke, resp.StatusCode, body)
		}
		if resp, _ := h.as(phone, http.MethodGet, "/api/v1/auth/me", nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("revoke=%v: the session that changed the password: %d", revoke, resp.StatusCode)
		}
		if revoke {
			continue
		}
		list := h.passkeyList(phone)
		if resp, body := h.as(phone, http.MethodDelete, "/api/v1/auth/passkeys/"+jsonInt(list[0].ID), nil); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete: %d %s", resp.StatusCode, body)
		}
		if resp, _ := h.as(phone, http.MethodGet, "/api/v1/auth/me", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("the key's session after the key is deleted: %d, want 401", resp.StatusCode)
		}
	}
}

// The login page offers a passkey while the panel has one to sign in with.
func TestLoginMethodsOfferPasskeys(t *testing.T) {
	h := passkeyHarness(t)
	offered := func() bool {
		t.Helper()
		resp, body := h.do(http.MethodGet, "/"+adminPath+"/api/v1/auth/login/methods", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("methods: %d %s", resp.StatusCode, body)
		}
		var m struct {
			Passkey bool `json:"passkey"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatal(err)
		}
		return m.Passkey
	}
	if offered() {
		t.Fatal("a passkey offered before there is one")
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	dev := adminDevice(virtualwebauthn.AuthenticatorOptions{})
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	resp, body := h.addPasskey(passkeyRP, dev, cred)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	if !offered() {
		t.Fatal("a passkey not offered while there is one")
	}
	var added struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &added); err != nil {
		t.Fatal(err)
	}
	if resp, body := h.do(http.MethodDelete, "/"+adminPath+"/api/v1/auth/passkeys/"+jsonInt(added.ID), nil, map[string]string{"X-CSRF-Token": h.csrf}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	if offered() {
		t.Fatal("a passkey still offered after the last one is deleted")
	}
}
