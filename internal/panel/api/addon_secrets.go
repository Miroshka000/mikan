package api

import (
	"context"
	"net/http"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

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
// or a signature by it, which is as good. Without the line it does not get it.
func (h *handlers) auditSecretRead(ctx context.Context, p v3auth.Principal, name string) error {
	reads := &h.d.AddonGate.reads
	if !reads.first(p.IID, name, p.Epoch) {
		return nil
	}
	err := audit.Write(ctx, h.d.Store.Q, h.d.Now(), audit.Entry{Action: "addon.secret_read", TargetType: "addon", TargetID: p.IID, IP: clientOf(ctx).IP,
		Details: withAuditActor(map[string]any{"secret": name, "epoch": p.Epoch}, addonAuditActor(p))})
	if err != nil {
		reads.forget(p.IID, name)
	}
	return err
}

// secretReads are the epochs of the installations in which the journal was last told that they read a
// secret. The names are those of their manifests, so there are few.
type secretReads struct {
	mu    sync.Mutex
	epoch map[[2]string]int64 // by iid and name
}

// first says whether iid has not read the secret name in epoch, and remembers that it has.
func (r *secretReads) first(iid, name string, epoch int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := [2]string{iid, name}
	if told, ok := r.epoch[key]; ok && told == epoch {
		return false
	}
	if r.epoch == nil {
		r.epoch = map[[2]string]int64{}
	}
	r.epoch[key] = epoch
	return true
}

func (r *secretReads) forget(iid, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.epoch, [2]string{iid, name})
}
