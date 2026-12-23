package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/support"
)

// addonCtx is a request of an addon whose grant holds scopes, under the first of them; users:read
// opens pii when withPII, and is the scope of the request without another.
func addonCtx(withPII bool, scopes ...string) context.Context {
	g := addonauth.Grant{}
	for _, s := range scopes {
		g[s] = addonauth.Permission{}
	}
	if withPII {
		g[scopeUsersRead] = addonauth.Permission{Fields: []addonauth.FieldClass{addonauth.ClassPublic, addonauth.ClassPII}}
	}
	p := v3auth.Principal{IID: "i-1", Ref: "acme/shop", Version: "1.2.0", Grant: g, Scope: scopeUsersRead}
	if len(scopes) > 0 {
		p.Scope = scopes[0]
	}
	return v3auth.WithPrincipal(context.Background(), p)
}

// addonRefusal is the problem err is, failing the test when it is none.
func addonRefusal(t *testing.T, err error) *v3auth.Problem {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) || len(p.Errors) != 1 {
		t.Fatalf("%v is no addon problem with one error", err)
	}
	return p
}

func wantNever(t *testing.T, err error, location string) {
	t.Helper()
	p := addonRefusal(t, err)
	if p.Status != http.StatusForbidden || p.Detail != string(addonauth.CodeScopeNever) || p.Errors[0].Location != location {
		t.Fatalf("refusal %d %s at %s, want 403 scope_never at %s", p.Status, p.Detail, p.Errors[0].Location, location)
	}
}

// The fields requireSession keeps from a key stay closed to an addon, but for the ones §6.3
// opens to an ov scope it holds.
func TestRequireSessionForAddon(t *testing.T) {
	cases := []struct {
		name   string
		ctx    context.Context
		field  string
		passes bool
	}{
		{"host address under traffic-control", addonCtx(false, scopeTrafficControl), "address", true},
		{"host id under traffic-control", addonCtx(false, scopeTrafficControl), "host_id", true},
		{"site under pages", addonCtx(false, scopePages), "html", true},
		{"host address without the scope", addonCtx(false, "inbounds:write"), "address", false},
		{"site without the scope", addonCtx(false, scopeTrafficControl), "html", false},
		{"inbound template", addonCtx(false, scopeTrafficControl, "inbounds:write"), "config", false},
		{"client endpoint", addonCtx(false, scopeTrafficControl, "inbounds:write"), "client", false},
		{"own certificate", addonCtx(false, "inbounds:write"), "cert_pem", false},
		{"group appearance", addonCtx(false, "org:write"), "appearance", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := requireSession(tc.ctx, tc.field)
			if tc.passes {
				if err != nil {
					t.Fatalf("requireSession(%s) = %v, want nil", tc.field, err)
				}
				return
			}
			wantNever(t, err, "body."+tc.field)
		})
	}
	if requireSession(context.Background(), "config") != nil {
		t.Fatal("the admin's session is refused")
	}
	if keepsClient(context.Background()) || !keepsClient(addonCtx(false, "inbounds:write")) {
		t.Fatal("keepsClient: the admin keeps the endpoint, or an addon may change it")
	}
}

// An addon sees no secrets, the links only under users.link:read and the people only when the scope of
// its call opens them (TestAddonHidesPeopleByTheScopeOfTheCall).
func TestAddonHides(t *testing.T) {
	plain := addonCtx(false, scopeUsersRead)
	linked := addonCtx(true, scopeUsersLink)
	if !hidesSecrets(plain) || !hidesSecrets(linked) {
		t.Fatal("an addon sees secrets")
	}
	if !hidesLinks(plain) || hidesLinks(linked) {
		t.Fatalf("hidesLinks: without users.link:read %v, with it %v", hidesLinks(plain), hidesLinks(linked))
	}
	if !hidesPeople(plain) || hidesPeople(linked) {
		t.Fatalf("hidesPeople: without pii %v, with it %v", hidesPeople(plain), hidesPeople(linked))
	}
	admin := context.Background()
	if hidesSecrets(admin) || hidesLinks(admin) || hidesPeople(admin) {
		t.Fatal("the admin's session hides something")
	}
}

// The users are searched as far as the caller sees them: an addon by the tags, and by the
// names with pii, never by a field of class admin; the admin by every field; an operator who
// may not see the subscribers not at all, refused in its terms. What hidesPeople closes
// elsewhere answers the addon in its terms, the operator in its own.
func TestPeopleDenied(t *testing.T) {
	for name, c := range map[string]struct {
		ctx  context.Context
		want userSearch
	}{
		"addon without pii": {addonCtx(false, scopeUsersRead), userSearch{}},
		"addon with pii":    {addonCtx(true), userSearch{name: true}},
		"admin":             {context.Background(), userSearch{name: true, adminFields: true}},
	} {
		if f, err := newUserFilter(c.ctx, "", userFilterIn{Query: "ivan"}); err != nil || f.search != c.want {
			t.Errorf("%s searches %+v (%v), want %+v", name, f.search, err, c.want)
		}
	}
	blind := context.WithValue(context.Background(), keySupport, supportCtx{grant: db.SupportGrant{Level: support.LevelChange}})
	_, err := newUserFilter(blind, "", userFilterIn{Query: "ivan"})
	if status, m := statusOf(t, err); status != http.StatusForbidden || m.Detail != "support_denied" {
		t.Fatalf("operator without the subscribers: %d %s", status, m.Detail)
	}
	p := addonRefusal(t, peopleDenied(addonCtx(false, scopeUsersRead)))
	if p.Status != http.StatusForbidden || p.Detail != string(addonauth.CodeScopeDenied) || p.Errors[0].Value != scopeUsersRead {
		t.Fatalf("addon's refusal: %d %s %v", p.Status, p.Detail, p.Errors[0].Value)
	}
	if status, m := statusOf(t, peopleDenied(context.Background())); status != http.StatusForbidden || m.Detail != "support_denied" {
		t.Fatalf("operator's refusal %d %s", status, m.Detail)
	}
}

// An operation whose body is wider than its scope refuses an addon the fields of other scopes
// before it touches anything; the admin's session sets them as before.
func TestAddonFieldsOutsideScope(t *testing.T) {
	h := &handlers{}
	days, limit, outbound, name := int64(30), int64(1<<30), "warp", "n"
	var user patchUserInput
	user.Body.ExpiresAt = &time.Time{}
	_, err := h.updateUser(addonCtx(false, "users:write"), &user)
	wantNever(t, err, "body.expires_at")

	user = patchUserInput{}
	user.Body.TariffID = &days
	_, err = h.updateUser(addonCtx(false, "users:write"), &user)
	wantNever(t, err, "body.tariff_id")

	var created createUserInput
	created.Body.Name, created.Body.TariffID, created.Body.TrafficLimit = "a", 1, &limit
	_, err = h.createUser(addonCtx(false, "users:create"), &created)
	wantNever(t, err, "body.traffic_limit")

	var batch createUsersBatchInput
	batch.Body.Count, batch.Body.NamePattern, batch.Body.TariffID, batch.Body.TermDays = 2, "c{n}", 1, &days
	_, err = h.createUsersBatch(addonCtx(true, "users:create"), &batch)
	wantNever(t, err, "body.term_days")

	var inbound patchInboundInput
	inbound.Body.Outbound = &outbound
	_, err = h.updateInbound(addonCtx(false, "inbounds:write"), &inbound)
	wantNever(t, err, "body.outbound")

	var template createUserTemplateInput
	template.Body.Name, template.Body.TariffID, template.Body.Note = "Office", 1, "n"
	_, err = h.createUserTemplate(addonCtx(false, "org:write"), &template)
	wantNever(t, err, "body.note")
	_, err = h.updateUserTemplate(addonCtx(false, "org:write"), &putUserTemplateInput{ID: 1, Body: template.Body})
	wantNever(t, err, "body.note")

	user = patchUserInput{}
	user.Body.Name, user.Body.Tags = &name, &[]string{"vip"}
	if err := addonFieldsOnly(addonCtx(false, "users:write"), user.Body, addonUserWriteFields); err != nil {
		t.Fatalf("name and tags under users:write: %v", err)
	}
	created.Body.TrafficLimit = nil
	if err := addonFieldsOnly(addonCtx(false, "users:create"), created.Body, addonUserCreateFields); err != nil {
		t.Fatalf("a subscription by its tariff: %v", err)
	}
	user.Body.ExpiresAt = &time.Time{}
	if err := addonFieldsOnly(context.Background(), user.Body, addonUserWriteFields); err != nil {
		t.Fatalf("the admin's session: %v", err)
	}
}

// A template preview would fill in the snippets' secrets: an addon is refused it in its terms.
func TestPreviewSnippetsForAddon(t *testing.T) {
	h := &handlers{d: Deps{TemplatePreview: func(context.Context, subsrc.TemplatePreview) (subsrc.Preview, error) {
		t.Fatal("the preview ran")
		return subsrc.Preview{}, nil
	}}}
	var in previewSubTemplateInput
	in.Body.Body = "proxies: {{snippet:keys}}"
	_, err := h.previewSubTemplate(addonCtx(false, scopeTrafficControl), &in)
	wantNever(t, err, "body.body")
}

// auditLine is the last line of the journal and its details.
func auditLine(t *testing.T, q *db.Queries) (db.AuditLog, map[string]any) {
	t.Helper()
	rows, err := q.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
	if err != nil || len(rows) != 1 {
		t.Fatalf("the journal: %+v %v", rows, err)
	}
	details := map[string]any{}
	if err := json.Unmarshal([]byte(rows[0].Details.String), &details); err != nil {
		t.Fatalf("details %q: %v", rows[0].Details.String, err)
	}
	return rows[0], details
}

// An addon's line names the installation and no admin, whatever id the handler passed; a
// key's keeps the admin's id and names the key.
func TestAuditActor(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Unix(1_800_000_000, 0)
	h := &handlers{d: Deps{Store: st, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}

	h.audit(addonCtx(false, "promo:write"), 7, "promocode.update", "promocode", "1", map[string]any{"code": "A"})
	row, d := auditLine(t, st.Q)
	if row.AdminID.Valid || d["actor"] != "addon:i-1" || d["addon_ref"] != "acme/shop" || d["addon_version"] != "1.2.0" || d["code"] != "A" {
		t.Fatalf("addon's line: admin %v, details %v", row.AdminID, d)
	}

	keyCtx := context.WithValue(ctx, keyAPIKey, db.ApiKey{Prefix: "mk_abc"})
	h.audit(keyCtx, 7, "promocode.update", "promocode", "1", "plain")
	row, d = auditLine(t, st.Q)
	if row.AdminID.Int64 != 7 || d["api_key"] != "mk_abc" || d["details"] != "plain" || d["actor"] != nil {
		t.Fatalf("key's line: admin %v, details %v", row.AdminID, d)
	}

	// A code an addon made is nobody's: the admin id 0 of its session is no admin's row.
	addon := addonCtx(false, "promo:write")
	p, _ := v3auth.PrincipalOf(addon)
	p.Grant["promo:write"] = addonauth.Permission{Limits: map[string]int64{"discount_pct_max": 10, "uses_per_code_max": 5}}
	out, err := h.createPromocode(addon, &struct{ Body PromoBody }{Body: PromoBody{Code: "ADDON10", Type: "percent", Value: 10, PerUserLimit: 1, MaxUses: new(int64(5))}})
	if err != nil {
		t.Fatalf("createPromocode for an addon: %v", err)
	}
	code, err := st.Q.GetPromoCode(ctx, out.Body.ID)
	if err != nil || code.CreatedBy.Valid {
		t.Fatalf("the code's author: %+v %v", code.CreatedBy, err)
	}
	row, d = auditLine(t, st.Q)
	if row.Action != "promocode.create" || row.AdminID.Valid || d["actor"] != "addon:i-1" {
		t.Fatalf("code's line: %s admin %v, details %v", row.Action, row.AdminID, d)
	}
}
