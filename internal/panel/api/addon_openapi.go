package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	lru "github.com/hashicorp/golang-lru/v2"

	"mikan/internal/panel/addons/addonapi"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// The description of the API for an addon (spec §6.8): the operations its grant lets it call and
// the fields it gets in their answers, so that the SDK tells what is open without a request.

const addonOpenAPIPath = "/api/v1/addon/openapi.json"

// addonDocsKept is how many reduced documents are kept, some hundreds of KiB each.
const addonDocsKept = 16

// fieldClassPrefix is how fields.yaml names a schema of the OpenAPI document.
const fieldClassPrefix = "openapi."

// addonDocKey is all a reduced document depends on: the grant, which its revision and the build
// it is of name, and what Decide asks of the installation besides.
type addonDocKey struct {
	iid, digest string
	rev         int64
	tier        addonauth.Tier
	devMode     bool
}

type addonDoc struct {
	body []byte
	etag string
}

// addonDocs keeps the reduced documents: the panel's is over a MiB, so one is made for a grant
// and not for a request. The lock is held while one is made: many asking at once cost one.
type addonDocs struct {
	mu   sync.Mutex
	kept *lru.Cache[addonDocKey, addonDoc]
	// panel is the panel's own document, which stays as it is once every operation is registered.
	panel []byte
	rules addonapi.Rules
}

// of is the document of p's grant.
func (d *addonDocs) of(api huma.API, p v3auth.Principal) (addonDoc, error) {
	key := addonDocKey{iid: p.IID, digest: p.Digest, rev: p.GrantRev, tier: p.Tier, devMode: p.DevMode}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.prepare(api); err != nil {
		return addonDoc{}, err
	}
	if doc, ok := d.kept.Get(key); ok {
		return doc, nil
	}
	filter, err := addonDocFilter(api, p)
	if err != nil {
		return addonDoc{}, err
	}
	body, err := addonapi.Reduce(d.panel, d.rules, filter)
	if err != nil {
		return addonDoc{}, err
	}
	sum := sha256.Sum256(body)
	doc := addonDoc{body: body, etag: `"` + hex.EncodeToString(sum[:]) + `"`}
	d.kept.Add(key, doc)
	return doc, nil
}

func (d *addonDocs) prepare(api huma.API) error {
	if d.panel != nil {
		return nil
	}
	kept, err := lru.New[addonDocKey, addonDoc](addonDocsKept)
	if err != nil {
		return err
	}
	panel, err := json.Marshal(api.OpenAPI())
	if err != nil {
		return fmt.Errorf("the panel's OpenAPI document: %w", err)
	}
	d.kept, d.rules, d.panel = kept, addonDocRules(), panel
	return nil
}

func addonDocRules() addonapi.Rules {
	classes := map[string]map[string]string{}
	for key, fields := range spec.FieldClasses {
		name, ok := strings.CutPrefix(key, fieldClassPrefix)
		if !ok {
			continue
		}
		classes[name] = make(map[string]string, len(fields))
		for field, class := range fields {
			classes[name][field] = string(class)
		}
	}
	return addonapi.Rules{Classes: classes}
}

// addonDocFilter is what p's grant leaves of the document: the classes OpenClasses opens under
// each scope and PartClasses in the parts of another one, and the operations addonCall would let through.
func addonDocFilter(api huma.API, p v3auth.Principal) (addonapi.Filter, error) {
	scopes := make(map[string][]string, len(p.Grant))
	for scope := range p.Grant {
		if _, known := spec.Scopes[scope]; !known {
			continue
		}
		open, err := v3auth.OpenClasses(p, scope)
		if err != nil {
			return addonapi.Filter{}, err
		}
		for _, class := range open {
			scopes[scope] = append(scopes[scope], string(class))
		}
	}
	open, err := v3auth.PartClasses(p)
	if err != nil {
		return addonapi.Filter{}, err
	}
	parts := make(map[string][]string, len(open))
	for key, classes := range open {
		schema := strings.TrimPrefix(key, fieldClassPrefix)
		for _, class := range classes {
			parts[schema] = append(parts[schema], string(class))
		}
	}
	callable := map[string]bool{}
	for _, item := range api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op != nil && addonMayCall(op, p) {
				callable[op.OperationID] = true
			}
		}
	}
	return addonapi.Filter{Scopes: scopes, Parts: parts, Allows: func(id string) bool { return callable[id] }}, nil
}

// addonMayCall: some call of op by p is let through, one that names an object within the grant and
// carries whatever headers op wants. An operation the grant opens for no object, or whose budget
// the admin left at zero, is refused each time.
func addonMayCall(op *huma.Operation, p v3auth.Principal) bool {
	mark, marked := op.Metadata[addonMarkKey].(addonauth.Mark)
	if !marked || !reckons(op, mark) {
		return false
	}
	opens := func(scope string) bool {
		req := addonauth.Request{Operation: op.OperationID, Scope: scope, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant, HasInteraction: true, HasIdempotencyKey: true}
		if mark.Object != nil {
			req.Object = &addonauth.ObjectMatch{Selectors: p.Grant[scope].Objects}
		}
		return addonauth.Decide(req).Allowed
	}
	// A change of an object may set the fields of another scope alone (calledScopes).
	return opens(mark.Scope) || mark.Object != nil && slices.ContainsFunc(slices.Collect(maps.Values(mark.BodyScopes)), opens)
}

type addonOpenAPIInput struct {
	AddonHintLang
	IfNoneMatch string `header:"If-None-Match" doc:"ETag прошлого ответа: описание не изменилось — 304 без тела"`
}

type addonOpenAPIOutput struct {
	Status      int
	ContentType string `header:"Content-Type"`
	ETag        string `header:"ETag" doc:"Меняется вместе с грантом и версией панели"`
	Body        []byte
}

func (h *handlers) registerAddonOpenAPI() {
	huma.Register(h.api, huma.Operation{OperationID: "get-addon-openapi", Method: http.MethodGet, Path: addonOpenAPIPath,
		Summary: "Описание API по гранту аддона",
		Description: "Только на слушателе аддонов. OpenAPI 3.1 с операциями, которые открывает грант установки, и с теми полями ответов, которые она получит. " +
			"Изменился грант — следующий ответ уже по новому. Документ большой: с `If-None-Match` неизменный не передаётся.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}},
		Responses: map[string]*huma.Response{
			"200": {Description: "Документ OpenAPI", Content: map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Type: huma.TypeObject, AdditionalProperties: &huma.Schema{}}}}},
			"304": {Description: "Не изменился"},
		}}, h.addonOpenAPI)
}

func (h *handlers) addonOpenAPI(ctx context.Context, in *addonOpenAPIInput) (*addonOpenAPIOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	doc, err := h.d.AddonGate.docs.of(h.api, p)
	if err != nil {
		return nil, fmt.Errorf("the description of the API for %s: %w", p.IID, err)
	}
	out := &addonOpenAPIOutput{Status: http.StatusOK, ContentType: "application/json", ETag: doc.etag, Body: doc.body}
	if etagNamed(in.IfNoneMatch, doc.etag) {
		out.Status, out.Body = http.StatusNotModified, nil
	}
	return out, nil
}

// etagNamed: If-None-Match names etag, in a list and as a weak one too.
func etagNamed(ifNoneMatch, etag string) bool {
	return slices.ContainsFunc(strings.Split(ifNoneMatch, ","), func(one string) bool {
		one = strings.TrimSpace(one)
		return one == "*" || strings.TrimPrefix(one, "W/") == etag
	})
}
