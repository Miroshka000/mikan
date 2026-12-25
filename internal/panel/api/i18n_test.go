package api

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
)

// codeSources are where error codes the web shows are written: the API's own (huma's
// top-level code and an ErrorDetail's Message), and the packages whose codes the API
// passes on as a detail's Message (templates, presets, WARP, Clash rules, payments).
var codeSources = []struct {
	dir      string
	patterns []*regexp.Regexp
}{
	{"internal/panel/api", []*regexp.Regexp{
		regexp.MustCompile(`huma\.Error\d{3}[A-Za-z]*\(\s*"([a-z][a-z0-9_]*)"\s*[,)]`),
		regexp.MustCompile(`Message:\s*"([a-z][a-z0-9_]*)"\s*[,}]`),
		// fielderr.go and order.go: the code is the last literal of fieldErr and refusal, the
		// one before the value of fieldErrValue and fieldDetail, and before the func of setOrder.
		regexp.MustCompile(`\b(?:fieldErr|refusal)\([^\n]*"([a-z][a-z0-9_]*)"\)`),
		regexp.MustCompile(`\b(?:field(?:ErrValue|Detail)|setOrder)\([^\n]*?,\s*"([a-z][a-z0-9_]*)"\s*,`),
	}},
	{"internal/proto", []*regexp.Regexp{failCode, structCode}},
	{"internal/panel/presets", []*regexp.Regexp{failCode, structCode}},
	{"internal/panel/warp", []*regexp.Regexp{structCode}},
	{"internal/sub", []*regexp.Regexp{structCode}},
	{"internal/panel/subsrc", []*regexp.Regexp{structCode}},
	// billing.errCode keeps a provider's refusal in payments.error, for the history.
	{"internal/panel/billing", []*regexp.Regexp{structCode}},
	{"internal/panel/addons", []*regexp.Regexp{structCode}},
	// subpage's checks: bad(field, "code", value) and the image errors' texts.
	{"internal/panel/subpage", []*regexp.Regexp{regexp.MustCompile(`"([a-z][a-z0-9_]*)",\s*[^,()"]*\)`), regexp.MustCompile(`errors\.New\("([a-z][a-z0-9_]*)"\)`)}},
	// The server's routing: its refusals (domain.RoutingError, RoutingInUseError) and the geo
	// bases' failed downloads (geo.Base.Error). There a literal that starts with routing_ is a
	// code and nothing else. The sections of servers: the fields they refuse (sections.go).
	{"internal/panel/domain", []*regexp.Regexp{routingCode, sectionCode}},
	{"internal/panel/geo", []*regexp.Regexp{routingCode}},
}

var (
	// generatedFile marks generated tables, such as the addon contract's error codes: they list
	// codes, they do not send them, so the scan skips them.
	generatedFile = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)
	failCode      = regexp.MustCompile(`\bfail\(\s*"([a-z][a-z0-9_]*)"\s*[,)]`)
	structCode    = regexp.MustCompile(`\bCode:\s*"([a-z][a-z0-9_]*)"\s*[,}]`)
	routingCode   = regexp.MustCompile(`"(routing_[a-z0-9_]+)"`)
	sectionCode   = regexp.MustCompile(`\bfieldErr\([^\n]*"(section_[a-z0-9_]+)"\)`)
)

// codesByText reach the web as text with no literal the scan sees.
var codesByText = []string{
	// billing.errCode: payments.error of a paid payment the panel could not apply yet,
	// and billing.refundTrial for a paid trial it may neither give nor refund.
	"addon_unreachable", "no_slots", "timeout", "user_gone", "package_gone", "device_term_extended", "renewal_devices_added", "trial_refund_failed", "trial_refund_manual",
	// payments.error of an adapter of protocol v3: the panel's own codes (v3pay) and those the
	// official adapters give.
	"checkout_host_denied", "addon_unavailable", "addon_timeout", "adapter_bad_answer", "bad_credentials", "provider_unavailable", "tribute_no_product",
	// routing.Routes.Check, as a detail's Message.
	"routes_service", "routes_target", "routes_direct", "routes_dns", "routes_dns_policy",
	"routes_lists_many", "routes_list_name", "routes_list_url", "routes_list_behavior", "routes_list_format", "routes_servers",
	// apps.CheckError, as a detail's Message: the response rules of the subscription.
	"resp_rules_many", "resp_name", "resp_name_reserved", "resp_group_op", "resp_conds", "resp_group_empty", "resp_groups", "resp_kind", "resp_tariff", "resp_group", "resp_header", "resp_value", "resp_value_empty", "resp_regex",
	"resp_op", "resp_respond", "resp_format", "resp_template", "resp_text", "resp_html", "resp_headers_many", "resp_header_name", "resp_header_cache", "resp_header_value",
	// model.TemplateError of the subscription templates, as a detail's Message.
	"template_yaml", "template_empty", "template_groups", "template_group_name", "template_group_dup", "template_group_member", "template_group_type",
	"template_chain_hops", "template_chain_keys", "template_chain_builtin", "template_chain_group", "template_chain_dialer", "template_chain_loop",
	"template_rule", "template_rule_target", "template_rule_set", "template_filter", "template_json", "template_object", "template_shape",
	"template_tag", "template_tag_dup", "template_ask", "template_group_empty", "template_detour", "template_rule_set_tag", "template_final",
	"template_proxy_tag", "template_balancer_tag", "template_rule_to", "template_core",
	// checkCA, as a detail's Message.
	"email_invalid", "eab_kid_invalid", "eab_hmac_invalid", "zerossl_email_required", "google_eab_required",
	// spec.InstallError, v3consent.ChoiceError and the verdict of the documents of trust: why a version of
	// an addon of v3 is not installed (approvalErr).
	"holder_taken", "catalog_stale", "manifest_signature", "panel_outdated", "publisher_mismatch", "ns_reserved", "scope_required",
	"addon_revoked", "version_unsafe", "publisher_revoked", "tier_denied", "manifest_invalid",
	// v3index.SourceCode: what is wrong with a source's index of protocol 3.
	"source_rolled_back", "source_term_invalid", "source_stale",
	// subpage.AppLinkProblem: what is wrong with an own app's link.
	"app_link_invalid", "app_link_scheme", "app_link_url",
	// settingsRefusal: setting_ and the code of what is wrong with a value of an addon's form
	// (manifest.Problem, v3settings.Problem, v3secrets.Problem), as a detail's Message.
	"setting_required", "setting_unknown", "setting_type", "setting_enum", "setting_too_small", "setting_too_big", "setting_too_short", "setting_too_long",
	"setting_too_few", "setting_too_many", "setting_too_much", "setting_pattern", "setting_email", "setting_url", "setting_host", "setting_https", "setting_port",
	"setting_unavailable", "setting_not_found", "setting_not_public", "setting_telegram", "setting_characters",
	"setting_control_characters", "setting_host_denied", "setting_guessable",
}

// codesNotShown are sent but never shown by their text, so they need none.
var codesNotShown = map[string]bool{
	// Top-level codes of 409/422 that always carry details: the web shows the details.
	"validation": true, "invalid_config": true, "cascade": true, "warp": true,
	"bad_name": true, "bad_certificate": true, "bad_dest": true,
	// Statuses with texts of their own (errors.notFound, errors.tooMany, errors.noSlots).
	"not_found": true, "session_not_found": true, "rate_limited": true, "no_free_slots": true,
	// The login page words these itself.
	"invalid_credentials": true, "totp_required": true,
}

// Every error code the web can get has a text in both languages under errors.api of
// web/src/i18n: the web shows the bare code otherwise.
func TestErrorCodesHaveTexts(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	texts := map[string]map[string]any{}
	for _, lang := range []string{"ru", "en"} {
		raw, err := os.ReadFile(filepath.Join(root, "web", "src", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Errors struct {
				API map[string]any `json:"api"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s.json: %v", lang, err)
		}
		texts[lang] = f.Errors.API
	}
	where := map[string]string{} // code → the first file that sends it
	for _, src := range codeSources {
		err := filepath.WalkDir(filepath.Join(root, src.dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if generatedFile.Match(raw) {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			for _, re := range src.patterns {
				for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
					if _, ok := where[m[1]]; !ok {
						where[m[1]] = filepath.ToSlash(rel)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(where) < 100 {
		t.Fatalf("only %d codes found: the scan lost its way", len(where))
	}
	for _, e := range cascadeRefusals {
		where[e.Error()] = "cascadeError"
	}
	// What holds a port, as portError and checkSubPort tell it.
	for _, k := range domain.PortKinds() {
		h := domain.PortHolder{Kind: k}
		where[h.Code()], where[h.SubCode()] = "domain.PortHolder.Code", "domain.PortHolder.SubCode"
	}
	for _, code := range codesByText {
		where[code] = "codesByText"
	}
	codes := make([]string, 0, len(where))
	for code := range where {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		if codesNotShown[code] {
			continue
		}
		for _, lang := range []string{"ru", "en"} {
			if s, ok := texts[lang][code].(string); !ok || s == "" {
				t.Errorf("%s (%s): no errors.api.%s in %s.json", code, where[code], code, lang)
			}
		}
	}
	// A code that is no longer sent leaves the list.
	for code := range codesNotShown {
		if _, ok := where[code]; !ok {
			t.Errorf("codesNotShown has %s, which nothing sends", code)
		}
	}
}

// Every event type the panel emits has a name in both languages under webhooks.events of
// web/src/i18n: the picker of events on the webhooks page shows the bare type otherwise. A
// name left for a type the panel no longer emits goes too, so the two lists stay one.
func TestWebhookEventsHaveTexts(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, lang := range []string{"ru", "en"} {
		raw, err := os.ReadFile(filepath.Join(root, "web", "src", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Webhooks struct {
				Events map[string]map[string]string `json:"events"`
			} `json:"webhooks"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s.json: %v", lang, err)
		}
		for _, typ := range events.Types() {
			group, name, _ := strings.Cut(typ, ".")
			if f.Webhooks.Events[group][name] == "" {
				t.Errorf("%s: no webhooks.events.%s in %s.json", typ, typ, lang)
			}
		}
		for group, names := range f.Webhooks.Events {
			for name := range names {
				if !events.Known(group + "." + name) {
					t.Errorf("%s.json: webhooks.events.%s.%s names no event the panel emits", lang, group, name)
				}
			}
		}
	}
}
