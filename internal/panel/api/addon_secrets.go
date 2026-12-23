package api

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sync/singleflight"

	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/audit"
)

// The secrets of an addon of protocol v3 as it uses them itself (spec §9.3): it checks a signature by
// any of them, and those with delivery: value it reads and signs with. How they go into a request is
// addon_net_fetch.go, and how the admin enters them addon_settings_admin.go.

//nolint:gosec // G101 takes the path of the operations for a secret.
const addonSecretPath = "/api/v1/addon/secrets/{name}"

// AddonSignedData is what a signature is of.
type AddonSignedData struct {
	_          struct{} `additionalProperties:"true"`
	Data       *string  `json:"data,omitempty" doc:"Подписанный текст"`
	DataBase64 []byte   `json:"data_base64,omitempty" doc:"Подписанные байты, вместо data"`
}

// bytes is the data, which is in one of the two fields and may be empty.
func (d AddonSignedData) bytes() ([]byte, error) {
	switch {
	case d.Data != nil && d.DataBase64 != nil:
		return nil, &netfetch.FieldError{Field: "data_base64", Code: netfetch.FieldConflict}
	case d.Data != nil:
		return []byte(*d.Data), nil
	case d.DataBase64 != nil:
		return d.DataBase64, nil
	}
	return nil, &netfetch.FieldError{Field: "data", Code: netfetch.FieldRequired}
}

type addonSecretInput struct {
	AddonHintLang
	Name string `path:"name" doc:"Имя секрета из манифеста"`
}

type addonSecretVerifyInput struct {
	AddonHintLang
	Name string `path:"name" doc:"Имя секрета из манифеста"`
	Item string `header:"Mikan-Item" doc:"id элемента configure: проверяется секрет, который админ сейчас сохраняет"`
	Body struct {
		AddonSignedData
		MAC         string `json:"mac,omitempty" doc:"Подпись. У equal её нет"`
		MACEncoding string `json:"mac_encoding,omitempty" doc:"hex, он же без поля, или base64"`
		Alg         string `json:"alg" doc:"hmac-sha256, hmac-sha1, hmac-sha512 или equal: equal сравнивает data с самим значением"`
	}
}

type addonSecretVerifyOutput struct {
	Body struct {
		Valid bool `json:"valid"`
	}
}

type addonSecretHMACInput struct {
	AddonHintLang
	Name string `path:"name" doc:"Имя секрета из манифеста"`
	Body struct {
		AddonSignedData
		MACEncoding string `json:"mac_encoding,omitempty" doc:"hex, он же без поля, или base64"`
		Alg         string `json:"alg" doc:"hmac-sha256, hmac-sha1 или hmac-sha512"`
	}
}

type addonSecretHMACOutput struct {
	Body struct {
		MAC string `json:"mac"`
	}
}

type addonSecretOutput struct {
	Body struct {
		Value string `json:"value"`
	}
}

func (h *handlers) registerAddonSecrets() {
	op := func(id, method, path, summary, description string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Description: "Только на слушателе аддонов. " + description,
			Tags: []string{"addon"}, Security: []map[string][]string{{}}, Metadata: secretBody}
	}
	huma.Register(h.api, op("verify-addon-secret", http.MethodPost, addonSecretPath+"/verify", "Проверить подпись секретом аддона",
		"Подпись не сошлась — 200 с `valid: false`; после 10 таких ответов за час по одному секрету — 429 `rate_limited` со значением `verify_failures`."), h.verifyAddonSecret)
	huma.Register(h.api, op("hmac-addon-secret", http.MethodPost, addonSecretPath+"/hmac", "Подписать секретом аддона",
		"Только у секрета с `delivery: value`, у остальных — 403 `secret_ref_only`."), h.hmacAddonSecret)
	huma.Register(h.api, op("get-addon-secret", http.MethodGet, addonSecretPath, "Значение секрета аддона",
		"Только у секрета с `delivery: value`, у остальных — 403 `secret_ref_only`."), h.getAddonSecret)
}

func (h *handlers) verifyAddonSecret(ctx context.Context, in *addonSecretVerifyInput) (*addonSecretVerifyOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	data, err := in.Body.bytes()
	if err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	out := &addonSecretVerifyOutput{}
	out.Body.Valid, err = h.d.AddonGate.Secrets.Verify(ctx, secretUser(p, in.Item), in.Name,
		v3secrets.Signature{Alg: in.Body.Alg, Data: data, MAC: in.Body.MAC, Encoding: in.Body.MACEncoding})
	if err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	return out, nil
}

func (h *handlers) hmacAddonSecret(ctx context.Context, in *addonSecretHMACInput) (*addonSecretHMACOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	data, err := in.Body.bytes()
	if err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	out := &addonSecretHMACOutput{}
	out.Body.MAC, err = h.d.AddonGate.Secrets.MAC(ctx, secretUser(p, ""), in.Name,
		v3secrets.Signature{Alg: in.Body.Alg, Data: data, Encoding: in.Body.MACEncoding})
	if err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	return out, h.auditSecretRead(ctx, p, in.Name)
}

func (h *handlers) getAddonSecret(ctx context.Context, in *addonSecretInput) (*addonSecretOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	out := &addonSecretOutput{}
	var err error
	if out.Body.Value, err = h.d.AddonGate.Secrets.Read(ctx, secretUser(p, ""), in.Name); err != nil {
		return nil, secretRefusal(err, in.lang)
	}
	return out, h.auditSecretRead(ctx, p, in.Name)
}

// auditSecretRead has the journal say once an epoch that the addon p got the value of the secret name,
// or a signature by it, which is as good. Until the line is written it does not get it. The addon can
// hang up on the request, so the line does not go by its context.
func (h *handlers) auditSecretRead(ctx context.Context, p v3auth.Principal, name string) error {
	return h.d.AddonGate.reads.tell(secretRead{iid: p.IID, name: name, epoch: p.Epoch}, func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), secretReadLineTimeout)
		defer cancel()
		return audit.Write(ctx, h.d.Store.Q, h.d.Now(), audit.Entry{Action: "addon.secret_read", TargetType: "addon", TargetID: p.IID, IP: clientOf(ctx).IP,
			Details: withAuditActor(map[string]any{"secret": name, "epoch": p.Epoch}, addonAuditActor(p))})
	})
}

// secretReadLineTimeout bounds the writing of a line of the journal about a secret read.
const secretReadLineTimeout = 10 * time.Second

// secretRead is that an installation read a secret in an epoch of its own.
type secretRead struct {
	iid, name string
	epoch     int64
}

// secretReads are the epochs of the installations in which the journal was last told that they read a
// secret. The names are those of their manifests, so there are few.
type secretReads struct {
	lines singleflight.Group  // the lines written now
	mu    sync.Mutex          // guards epoch alone, never the writing
	epoch map[[2]string]int64 // by iid and name
}

// tell has write tell the journal of read unless it has. Of the requests at a time one writes and the
// others wait for what comes of it; a line that was not written is told of again.
func (r *secretReads) tell(read secretRead, write func() error) error {
	if r.told(read) {
		return nil
	}
	_, err, _ := r.lines.Do(fmt.Sprintf("%s/%d/%s", read.iid, read.epoch, read.name), func() (any, error) {
		// One that looked before the line was written may come after its writing is over.
		if r.told(read) {
			return nil, nil
		}
		if err := write(); err != nil {
			return nil, err
		}
		r.keep(read)
		return nil, nil
	})
	return err
}

func (r *secretReads) told(read secretRead) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	epoch, ok := r.epoch[[2]string{read.iid, read.name}]
	return ok && epoch == read.epoch
}

func (r *secretReads) keep(read secretRead) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.epoch == nil {
		r.epoch = map[[2]string]int64{}
	}
	r.epoch[[2]string{read.iid, read.name}] = read.epoch
}
