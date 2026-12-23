package v3pay

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// The adapter learns that a header came with its key, and never the key; nothing the sender writes
// makes it think so. What is of the connection or of a proxy it does not get.
func TestWebhookHandsOverTheNotification(t *testing.T) {
	const passed = `{"settings": {"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b"}, "secrets": ["secret"], "remote_ip": "203.0.113.7", `
	tests := []struct {
		name   string
		header http.Header
		body   []byte
		want   string
	}{
		{"with the key", http.Header{"X-Secret": {merchantKey}, "X-Merchantid": {"5b0c"}}, []byte("{}"),
			`"headers": {"X-Merchantid": ["5b0c"]}, "secret_headers": {"X-Secret": "secret"}, "body_base64": "e30="}`},
		{"the key among others", http.Header{"X-Secret": {"other", merchantKey}}, nil,
			`"headers": {}, "secret_headers": {"X-Secret": "secret"}, "body_base64": ""}`},
		{"not quite the key", http.Header{"X-Secret": {merchantKey + " "}, "X-Other": {merchantKey + "1"}}, nil,
			`"headers": {"X-Secret": ["` + merchantKey + ` "], "X-Other": ["` + merchantKey + `1"]}, "secret_headers": {}, "body_base64": ""}`},
		{"claims to have it", http.Header{"Secret_headers": {"secret"}}, []byte(`{"secret_headers":{"X-Secret":"secret"}}`),
			`"headers": {"Secret_headers": ["secret"]}, "secret_headers": {}, "body_base64": "eyJzZWNyZXRfaGVhZGVycyI6eyJYLVNlY3JldCI6InNlY3JldCJ9fQ=="}`},
		{"what is not the provider's", http.Header{"Cookie": {"a"}, "Authorization": {"b"}, "Te": {"c"}, "Proxy-Authorization": {"d"}, "X-Forwarded-For": {"e"},
			"X-Real-Ip": {"f"}, "Forwarded": {"g"}, "Connection": {"h"}, "Content-Type": {"application/json"}}, nil,
			`"headers": {"Content-Type": ["application/json"]}, "secret_headers": {}, "body_base64": ""}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.platega()
			adapter := w.run("platega", `{"external_id": "inv-1"}`)
			was := tt.header.Clone()
			ext, err := w.pay.Webhook(t.Context(), "platega", Notification{RemoteIP: "203.0.113.7", Header: tt.header, Body: tt.body})
			if err != nil || ext != "inv-1" {
				t.Fatalf("%q, %v", ext, err)
			}
			if got, want := jsonOf(t, string(adapter.Items()[0].Body)), jsonOf(t, passed+tt.want); !reflect.DeepEqual(got, want) {
				t.Errorf("item\n%v\nwant\n%v", got, want)
			}
			if !reflect.DeepEqual(tt.header, was) {
				t.Errorf("the request's own headers changed: %v", tt.header)
			}
		})
	}
}

func TestWebhookBounds(t *testing.T) {
	names := func(n int) http.Header {
		h := http.Header{"Cookie": {strings.Repeat("a", webhookHeaderMax)}} // counts for nothing
		for i := range n {
			h[fmt.Sprintf("X-%d", i)] = []string{"1"}
		}
		return h
	}
	tests := []struct {
		name string
		n    Notification
		want error
	}{
		{"the largest body", Notification{Body: bytes.Repeat([]byte("a"), WebhookBodyMax)}, nil},
		{"a larger body", Notification{Body: bytes.Repeat([]byte("a"), WebhookBodyMax+1)}, ErrBodyTooLarge},
		{"the most headers", Notification{Header: names(webhookNamesMax)}, nil},
		{"one more header", Notification{Header: names(webhookNamesMax + 1)}, ErrTooManyHeaders},
		{"the longest headers", Notification{Header: http.Header{"X": {strings.Repeat("a", webhookHeaderMax-2), "b"}}}, nil},
		{"longer headers", Notification{Header: http.Header{"X": {strings.Repeat("a", webhookHeaderMax-1), "b"}}}, ErrTooManyHeaders},
	}
	w := newWorld(t)
	w.platega()
	w.run("platega", `{}`)
	for _, tt := range tests {
		if _, err := w.pay.Webhook(t.Context(), "platega", tt.n); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
}

// Without the key the panel cannot tell it from any other text, so the notification waits for the
// admin to enter it again rather than reach the adapter with the key in it.
func TestWebhookWaitsForAnUnreadableKey(t *testing.T) {
	w := newWorld(t)
	w.platega()
	w.withKey(strings.Repeat("0b", 32))
	adapter := w.run("platega", `{}`)
	_, err := w.pay.Webhook(t.Context(), "platega", Notification{Header: http.Header{"X-Secret": {merchantKey}}})
	wantError(t, err, CodeUnavailable, true)
	if items := adapter.Items(); len(items) > 0 || strings.Contains(err.Error(), merchantKey) {
		t.Errorf("%v, items %v", err, items)
	}
}
