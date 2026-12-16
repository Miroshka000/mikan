package spec

import (
	"slices"
	"testing"
)

func consentOf(t *testing.T, g Grant, tier Tier, lang Lang) string {
	t.Helper()
	a, err := Assess(g, tier, false)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := Consent(a, lang)
	if err != nil {
		t.Fatal(err)
	}
	return lines[0].Text
}

func TestConsentTexts(t *testing.T) {
	const tib = int64(1) << 40
	cases := []struct {
		name string
		p    Permission
		tier Tier
		lang Lang
		want string
	}{
		{"users:read without pii", Permission{Scope: "users:read"}, TierCommunity, LangRu,
			"Видеть собеседника: состояние, тариф, срок и трафик"},
		{"users:read with pii", Permission{Scope: "users:read", Objects: SelectorContacts, Fields: []FieldClass{FieldPii}}, TierCommunity, LangEn,
			"See the add-on's contacts: state, tariff, expiry and traffic, name and Telegram"},
		{"users:grant with limits and a size", Permission{Scope: "users:grant", Objects: SelectorContacts,
			Limits: map[string]int64{"days_per_day": 300, "bytes_per_day": 100 * tib, "switches_per_day": 5}}, TierCommunity, LangRu,
			"Начислять дни и трафик контактам аддона и менять тариф: до 300 дн., 100 ТиБ и 5 смен тарифа в сутки"},
		{"users:grant defaults", Permission{Scope: "users:grant"}, TierCommunity, LangEn,
			"Grant days and traffic to the interacting subscriber and switch their tariff: up to 30 days, 0 B and 0 tariff switches a day"},
		{"genitive after у", Permission{Scope: "users.fields:read", Objects: SelectorAll}, TierCommunity, LangRu,
			"Видеть поля, которые завёл админ, и их значения у всех подписчиков"},
		{"nominative in brackets", Permission{Scope: "promo:read", Objects: SelectorAll}, TierCommunity, LangRu,
			"Видеть промокоды (все) и их погашения"},
		{"brackets added for a list of objects", Permission{Scope: "catalog:write",
			Ranges: map[string][]PriceRange{"price_per_30d_bounds": {{Currency: "RUB", Min: 10000, Max: 50000}}}}, TierCommunity, LangRu,
			"Менять тарифы, пакеты и офферы (созданные аддоном) в границах цен админа: за 30 дней RUB 10000–50000, за ГиБ не заданы; до 0 правок в сутки. Бессрочные тарифы, тарифы без лимита трафика, подарки, серверы и группы аддон не задаёт"},
		{"allowlist", Permission{Scope: "users:create", Lists: map[string][]int64{"tariffs": {3, 5}},
			Limits: map[string]int64{"users_per_day": 10}}, TierCommunity, LangEn,
			"Create subscriptions only on tariffs 3, 5: up to 10 a day"},
		{"empty allowlist", Permission{Scope: "users:create"}, TierCommunity, LangRu,
			"Создавать подписки только по тарифам не заданы: до 0 в сутки"},
		{"limit that binds the tier", Permission{Scope: "accounts:link", Limits: map[string]int64{"transfers_per_day": 5}}, TierCommunity, LangRu,
			"Просить перенос и отвязку подписки; владелец подтверждает каждую просьбу кнопкой панели, до 5 просьб в сутки"},
		{"limit that does not bind the tier", Permission{Scope: "accounts:link"}, TierOfficial, LangEn,
			"Request subscription transfer and unlink; the owner confirms each request with a panel button"},
		{"refs", Permission{Scope: "events.x:read", Refs: []string{"acme/referrals", "acme/cashback"}}, TierCommunity, LangEn,
			"Receive events of add-ons acme/referrals, acme/cashback"},
		{"dative", Permission{Scope: "balance:credit", Objects: SelectorEvent, Limits: map[string]int64{"credit_minor_per_day": 50000}}, TierCommunity, LangRu,
			"Начислять деньги на баланс участника события: до 50000 в сутки"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := consentOf(t, Grant{Permissions: []Permission{tc.p}}, tc.tier, tc.lang); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// A segment on self-written fields reads as all in the consent window (K2).
func TestConsentShowsSelfWrittenSegmentAsAll(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "users:read", Objects: SelectorSegment, SegmentFields: []string{"folder"}},
		{Scope: "users:write"}}}
	const want = "Видеть всех подписчиков: состояние, тариф, срок и трафик"
	if got := consentOf(t, g, TierCommunity, LangRu); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestConsentRefusesLimitAboveMax(t *testing.T) {
	a, err := Assess(Grant{Permissions: []Permission{{Scope: "users:grant", Limits: map[string]int64{"days_per_day": 4000}}}}, TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Consent(a, LangRu); err == nil {
		t.Error("days_per_day above the scope's max rendered")
	}
}

// Every scope renders with each allowed selector, field class, tier and language, so a new
// template with an unknown placeholder or a Russian word without a case fails here.
func TestConsentRendersEveryScope(t *testing.T) {
	tiers := []Tier{TierCore, TierOfficial, TierVerified, TierCommunity, TierLocal}
	for _, name := range ScopeNames {
		s := Scopes[name]
		for _, sel := range append(slices.Clone(s.Objects), "") {
			for _, fields := range [][]FieldClass{nil, s.OptionalFields} {
				p := Permission{Scope: name, Objects: sel, Fields: fields, Refs: []string{"acme/referrals"}}
				for _, tier := range tiers {
					a, err := Assess(Grant{Permissions: []Permission{p}}, tier, false)
					if err != nil {
						t.Fatalf("%s{%s}: %v", name, sel, err)
					}
					for _, lang := range []Lang{LangRu, LangEn} {
						if _, err := Consent(a, lang); err != nil {
							t.Errorf("%s{%s}: %v", name, sel, err)
						}
					}
				}
			}
		}
	}
}
