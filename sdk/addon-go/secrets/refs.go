package secrets

import (
	"context"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/layer"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

var (
	opFetch  = layer.Operation("fetch-addon-net")
	opVerify = layer.Operation("verify-addon-secret")
	opHMAC   = layer.Operation("hmac-addon-secret")
	opValue  = layer.Operation("get-addon-secret")
)

// Value is a secret itself. Whatever prints it, fmt, log/slog or encoding/json, prints a mask;
// v.Reveal() is the value.
type Value = redact.Secret

// Refs are the secrets of the manifest by name, as the handler they were given to uses them. While
// it checks what the admin is about to save, Fetch and Verify take the values he has just entered.
type Refs struct {
	client  *api.Client
	handler context.Context
}

// New is the secrets the handler of ctx reaches by c; the SDK makes those an addon uses.
func New(ctx context.Context, c *api.Client) Refs { return Refs{client: c, handler: ctx} }

// Verify checks the signature mac of data by a secret, without its value: a partner's webhook, for
// one. alg is hmac-sha256, hmac-sha1, hmac-sha512 or another the panel knows; mac is in hex or
// base64. The alg equal compares data with the secret itself, and mac is "" then. After ten
// signatures that did not fit in an hour the panel refuses with rate_limited.
func (r Refs) Verify(ctx context.Context, name, alg string, data []byte, mac string) (bool, error) {
	ctx, cancel := r.within(ctx)
	defer cancel()
	body := signed{Data: bytesOf(data), Alg: alg, MAC: mac}
	if mac != "" && !isHex(mac) {
		body.Encoding = "base64"
	}
	var answer struct {
		Valid bool `json:"valid"`
	}
	err := r.client.Do(ctx, opVerify, api.Request{Path: []string{name}, Body: body}, &answer)
	return answer.Valid && err == nil, err
}

// Sign signs data by a secret with delivery: value and gives the signature in hex. alg is one of
// the hmac of Verify.
func (r Refs) Sign(ctx context.Context, name, alg string, data []byte) (string, error) {
	var answer struct {
		MAC string `json:"mac"`
	}
	err := r.client.Do(ctx, opHMAC, api.Request{Path: []string{name}, Body: signed{Data: bytesOf(data), Alg: alg}}, &answer)
	return answer.MAC, err
}

// Value reads a secret with delivery: value, for a protocol the panel cannot put it into. The
// panel writes into its journal that the addon has read it.
func (r Refs) Value(ctx context.Context, name string) (Value, error) {
	var answer struct {
		Value string `json:"value"`
	}
	err := r.client.Do(ctx, opValue, api.Request{Path: []string{name}}, &answer)
	return redact.NewSecret(answer.Value), err
}

// signed is the body of the operations with a signature. The data goes as bytes, and always goes:
// an empty body may be signed too.
type signed struct {
	Data     []byte `json:"data_base64"`
	Alg      string `json:"alg"`
	MAC      string `json:"mac,omitempty"`
	Encoding string `json:"mac_encoding,omitempty"`
}

// isHex tells hex from base64. The base64 of a digest ends with =, as no digest is of a multiple of
// three bytes.
func isHex(mac string) bool {
	return strings.Trim(mac, "0123456789abcdefABCDEF") == ""
}

// within is ctx as a call of the handler: it names the handler's item, with which alone the panel
// shows the values not saved yet, and ends with the handler. A request made by http.NewRequest has
// neither by itself.
func (r Refs) within(ctx context.Context) (context.Context, context.CancelFunc) {
	if item.From(ctx) == nil {
		if of := item.From(r.handler); of != nil {
			ctx = item.With(ctx, of)
		}
	}
	var cancel context.CancelFunc
	if at, bounded := r.handler.Deadline(); bounded {
		ctx, cancel = context.WithDeadline(ctx, at)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	unhook := context.AfterFunc(r.handler, cancel)
	return ctx, func() { unhook(); cancel() }
}

// bytesOf is data for a field that must be there: nil would be null, which is none.
func bytesOf(data []byte) []byte {
	if data == nil {
		return []byte{}
	}
	return data
}
