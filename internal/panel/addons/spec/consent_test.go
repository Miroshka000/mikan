package spec

import (
	"slices"
	"strings"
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
			"Видеть промокоды (все) без самих кодов и их погашения"},
		{"brackets added for a list of objects", Permission{Scope: "catalog:write",
			Ranges: map[string][]PriceRange{"price_per_30d_bounds": {{Currency: "RUB", Min: 10000, Max: 50000}}}}, TierCommunity, LangRu,
			"Менять тарифы, пакеты и офферы (созданные аддоном) в границах цен админа: за 30 дней RUB 100–500, за ГиБ не заданы; до 0 правок в сутки. Бессрочные тарифы, тарифы без лимита трафика, подарки, серверы и группы аддон не задаёт"},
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
			"Начислять деньги на баланс участника события: до 500 в сутки"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := consentOf(t, Grant{Permissions: []Permission{tc.p}}, tc.tier, tc.lang); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// The panel counts Telegram Stars whole and any other currency in hundredths, and the window shows
// money as the admin enters it: 100 rubles of a bound of 10000, never ten thousand of them.
func TestConsentShowsMoneyInWholeUnits(t *testing.T) {
	prices := func(currency string, lo, hi int64) Permission {
		return Permission{Scope: "catalog:write", Ranges: map[string][]PriceRange{"price_per_30d_bounds": {{Currency: currency, Min: lo, Max: hi}}}}
	}
	cases := []struct {
		p    Permission
		want string
	}{
		{prices("RUB", 0, 19900), "per 30 days RUB 0–199,"},
		{prices("RUB", 5, 10050), "per 30 days RUB 0.05–100.50,"},
		{prices("USDT", 1, 100), "per 30 days USDT 0.01–1,"},
		{prices("XTR", 1, 250), "per 30 days XTR 1–250,"},
		{Permission{Scope: "balance:credit", Limits: map[string]int64{"credit_minor_per_day": 10000000}}, "up to 100000 a day"},
		{Permission{Scope: "balance:credit", Limits: map[string]int64{"credit_minor_per_day": 150}}, "up to 1.50 a day"},
	}
	for _, tc := range cases {
		if got := consentOf(t, Grant{Permissions: []Permission{tc.p}}, TierCommunity, LangEn); !strings.Contains(got, tc.want) {
			t.Errorf("%+v: %q, want %q in it", tc.p, got, tc.want)
		}
	}
}

// A segment on self-written fields reads as all in the consent window (K2).
func TestConsentShowsSelfWrittenSegmentAsAll(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Folders: []int64{1}}},
		{Scope: "users:write"}}}
	const want = "Видеть всех подписчиков: состояние, тариф, срок и трафик"
	byState := Grant{Permissions: []Permission{
		{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{States: []string{"active"}}},
		{Scope: "users:grant"}}}
	for _, g := range []Grant{g, byState} {
		if got := consentOf(t, g, TierCommunity, LangRu); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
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

func TestPairTexts(t *testing.T) {
	pairs := Pairs(assess(t, referralsGrant(), TierCommunity), nil)
	cases := []struct {
		lang Lang
		want []PairLine
	}{
		{LangRu, []PairLine{
			{Reads: "Подписки: чтение (собеседник)", To: []string{"api.acme.dev", "страницы аддона в админке", "Подписки: начисление (изменения)"}},
			{Reads: "Подписки: начисление (контакты аддона)", To: []string{"api.acme.dev", "страницы аддона в админке"}},
			{Reads: "События оплат (контакты аддона)", To: []string{"api.acme.dev", "страницы аддона в админке", "Подписки: начисление (изменения)"}}}},
		{LangEn, []PairLine{
			{Reads: "Subscriptions: read (interacting subscriber)", To: []string{"api.acme.dev", "the add-on's admin pages", "Subscriptions: grant (changes)"}},
			{Reads: "Subscriptions: grant (add-on's contacts)", To: []string{"api.acme.dev", "the add-on's admin pages"}},
			{Reads: "Payment events (add-on's contacts)", To: []string{"api.acme.dev", "the add-on's admin pages", "Subscriptions: grant (changes)"}}}},
	}
	for _, tc := range cases {
		got, err := PairLines(pairs, tc.lang)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(got, tc.want, func(a, b PairLine) bool { return a.Reads == b.Reads && slices.Equal(a.To, b.To) }) {
			t.Errorf("%s: got  %q\nwant %q", tc.lang, got, tc.want)
		}
	}
}

// What a read covers: personal data and subscription links are named, the add-ons of
// events.x:read are listed, and a scope without a selector reads as its title.
func TestPairReadTexts(t *testing.T) {
	cases := []struct {
		pair Pair
		lang Lang
		want string
	}{
		{Pair{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}, LangRu, "Подписки: чтение (все, с персональными данными)"},
		{Pair{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}, LangEn, "Subscriptions: read (all, with personal data)"},
		{Pair{Scope: "users.link:read", Objects: SelectorOwn}, LangRu, "Ссылки подписок (созданные аддоном, со ссылками подписок)"},
		{Pair{Scope: "users.link:read", Objects: SelectorOwn}, LangEn, "Subscription links (created by the add-on, with subscription links)"},
		{Pair{Scope: "events.x:read", Objects: SelectorRefs, Refs: []string{"acme/a", "acme/b"}}, LangEn, "Other add-ons' events (acme/a, acme/b)"},
		{Pair{Scope: "catalog:read"}, LangRu, "Каталог: чтение"},
		{Pair{Scope: "bot:holder", Objects: SelectorBotContacts}, LangEn, "Bot holder (with personal data)"},
	}
	for _, tc := range cases {
		lines, err := PairLines([]Pair{tc.pair}, tc.lang)
		if err != nil {
			t.Fatal(err)
		}
		if lines[0].Reads != tc.want {
			t.Errorf("got %q, want %q", lines[0].Reads, tc.want)
		}
	}
}

// Every kind of channel reads in both languages; link hosts read as §8.3 and the author docs
// promise: subscribers will get links to them.
func TestChannelTexts(t *testing.T) {
	cases := []struct {
		c      Channel
		ru, en string
	}{
		{Channel{Kind: ChannelEgress, Target: "api.acme.dev"}, "api.acme.dev", "api.acme.dev"},
		{Channel{Kind: ChannelSettingsEgress}, "хосты из настроек", "hosts from the settings"},
		{Channel{Kind: ChannelLinks, Target: "acme.dev"}, "подписчикам будут приходить ссылки на acme.dev", "subscribers will get links to acme.dev"},
		{Channel{Kind: ChannelSettingsLinks}, "подписчикам будут приходить ссылки на хосты из настроек", "subscribers will get links to hosts from the settings"},
		{Channel{Kind: ChannelMessages, Target: "bot:send", Objects: SelectorContacts}, "сообщения бота контактам аддона", "bot messages to the add-on's contacts"},
		{Channel{Kind: ChannelMessages, Target: "bot:send", Objects: SelectorSubject}, "сообщения бота собеседнику", "bot messages to the interacting subscriber"},
		{Channel{Kind: ChannelMessages, Target: "bot:holder"}, "сообщения бота тем, кто ему писал", "bot messages to those who wrote to the bot"},
		{Channel{Kind: ChannelMessages, Target: "bot:chats"}, "посты в выданные чаты", "posts to granted chats"},
		{Channel{Kind: ChannelMessages, Target: "bot:broadcast", Objects: SelectorAll}, "рассылка панелью всем подписчикам", "panel broadcasts to all subscribers"},
		{Channel{Kind: ChannelMessages, Target: RouterTarget}, "ответы бота", "bot replies"},
		{Channel{Kind: ChannelNotify, Target: "notify.channels"}, "уведомления, которые доставляет аддон", "notifications the add-on delivers"},
		{Channel{Kind: ChannelRoutes, Target: "routes"}, "публичные адреса аддона", "the add-on's public addresses"},
		{Channel{Kind: ChannelEvents, Target: "events.publish"}, "события для других аддонов", "events for other add-ons"},
		{Channel{Kind: ChannelFrames, Target: "ui.pages"}, "страницы аддона в админке", "the add-on's admin pages"},
		{Channel{Kind: ChannelFrames, Target: "ui.slots"}, "слоты аддона в админке", "the add-on's admin slots"},
		{Channel{Kind: ChannelFrames, Target: "bot.miniapp"}, "Mini App аддона", "the add-on's Mini App"},
		{Channel{Kind: ChannelWrites, Target: "users:write"}, "Подписки: имя, теги, папка (изменения)", "Subscriptions: name, tags, folder (changes)"},
		{Channel{Kind: ChannelAlerts, Target: "alerts:send"}, "алерты вам в панели и в ваши каналы алертов", "alerts to you in the panel and to your alert channels"},
		{Channel{Kind: ChannelContribution, Target: "identity"}, "Внешние личности", "External identities"},
	}
	for _, tc := range cases {
		for lang, want := range map[Lang]string{LangRu: tc.ru, LangEn: tc.en} {
			if got, err := ChannelText(tc.c, lang); err != nil || got != want {
				t.Errorf("%v %s: got %q %v, want %q", tc.c, lang, got, err, want)
			}
		}
	}
}

// Every channel Assess can name has a text: a test of the whole catalogue, as for scopes.
func TestEveryChannelReads(t *testing.T) {
	g := Grant{SettingsExtensions: []string{ExtensionEgress, ExtensionLinks}, LinkHosts: []string{"acme.dev"},
		Egress: []EgressRule{{Host: "api.acme.dev"}}, Payment: PaymentAdapter{API: []string{"a.example"}, Checkout: []string{"c.example"}}}
	for path, c := range contributionChannels {
		if c.Kind != "" {
			g.Contributes = append(g.Contributes, path)
		}
	}
	for _, name := range ScopeNames {
		sel := Scopes[name].DefaultObjects
		if name == "bot:send" || name == "bot:broadcast" {
			sel = Scopes[name].Objects[len(Scopes[name].Objects)-1]
		}
		g.Permissions = append(g.Permissions, Permission{Scope: name, Objects: sel})
	}
	a := assess(t, g, TierOfficial)
	for _, c := range a.Channels {
		for _, lang := range []Lang{LangRu, LangEn} {
			if text, err := ChannelText(c, lang); err != nil || text == "" {
				t.Errorf("%v %s: %q %v", c, lang, text, err)
			}
		}
	}
}

func TestContributionLines(t *testing.T) {
	a := assess(t, referralsGrant(), TierCommunity)
	want := map[Lang][]ContributionLine{
		LangRu: {{Point: "events.subscribe", Text: "События (events.subscribe)"}, {Point: "bot.links", Text: "Ссылки в сообщениях бота", Danger: DangerLow},
			{Point: "ui.bundle", Text: "Страницы админки (ui.bundle)"}, {Point: "ui.pages", Text: "Страницы админки"}},
		LangEn: {{Point: "events.subscribe", Text: "Events (events.subscribe)"}, {Point: "bot.links", Text: "Links in bot messages", Danger: DangerLow},
			{Point: "ui.bundle", Text: "Admin pages (ui.bundle)"}, {Point: "ui.pages", Text: "Admin pages"}},
	}
	for lang, lines := range want {
		if got := ContributionLines(a, lang); !slices.Equal(got, lines) {
			t.Errorf("%s: got  %+v\nwant %+v", lang, got, lines)
		}
	}
}

// What waits for a phase reads with its title and the reason of points.yaml: it starts working
// in a later version (§3.4); what the panel does not know reads as its path.
func TestInactiveLines(t *testing.T) {
	a := assess(t, Grant{Inactive: []Inactive{
		{Point: "bot.commands", Reason: InactivePhase}, {Point: "events.publish", Reason: InactivePhase},
		{Scope: "bot:send", Reason: InactivePhase}, {Point: "bot.stickers", Reason: InactiveUnsupported}}}, TierCommunity)
	phase, unsupported := InactiveReasons[InactivePhase], InactiveReasons[InactiveUnsupported]
	want := map[Lang][]InactiveLine{
		LangRu: {{Point: "bot.commands", Title: "Команды бота", Reason: InactivePhase, Note: phase.Ru},
			{Point: "events.publish", Title: "События (events.publish)", Reason: InactivePhase, Note: phase.Ru},
			{Scope: "bot:send", Title: "Сообщения от бота", Reason: InactivePhase, Note: phase.Ru},
			{Point: "bot.stickers", Title: "bot.stickers", Reason: InactiveUnsupported, Note: unsupported.Ru}},
		LangEn: {{Point: "bot.commands", Title: "Bot commands", Reason: InactivePhase, Note: phase.En},
			{Point: "events.publish", Title: "Events (events.publish)", Reason: InactivePhase, Note: phase.En},
			{Scope: "bot:send", Title: "Bot messages", Reason: InactivePhase, Note: phase.En},
			{Point: "bot.stickers", Title: "bot.stickers", Reason: InactiveUnsupported, Note: unsupported.En}},
	}
	for lang, lines := range want {
		if got := InactiveLines(a, lang); !slices.Equal(got, lines) {
			t.Errorf("%s: got  %+v\nwant %+v", lang, got, lines)
		}
	}
}

// A key of contributes the panel does not know comes from a manifest the schema did not check
// (Р3): only a plain key reads as itself, anything else as a fixed text, so the manifest
// cannot put its own words in the window, bidi marks included.
func TestAnUnknownContributionReadsOnlyAsAPlainKey(t *testing.T) {
	cases := map[string]bool{
		"bot.stickers": true, "stickers_v2": true, strings.Repeat("a", 64): true,
		"bot.\u202esrekcits": false, "Проверено mikan": false, "bot stickers": false, "Bot.Stickers": false,
		"bot..stickers": false, strings.Repeat("a", 65): false, "": false,
	}
	unknown := map[Lang]string{LangRu: "Неизвестный вклад", LangEn: "Unknown contribution"}
	for path, plain := range cases {
		for _, lang := range []Lang{LangRu, LangEn} {
			want := unknown[lang]
			if plain {
				want = path
			}
			got := InactiveLines(Assessment{Inactive: []Inactive{{Point: path, Reason: InactiveUnsupported}}}, lang)
			if len(got) != 1 || got[0].Title != want {
				t.Errorf("%q %s: %+v, want the title %q", path, lang, got, want)
			}
		}
	}
}

func TestEgressLines(t *testing.T) {
	g := Grant{Egress: []EgressRule{{Host: "api.acme.dev", Ports: []int{443}}, {Host: "mail.acme.dev", Ports: []int{465, 587}}},
		Payment: PaymentAdapter{API: []string{"api.yookassa.ru"}}, SettingsExtensions: []string{ExtensionEgress}}
	want := map[Lang][]string{
		LangRu: {"Подключаться к api.acme.dev: порт 443", "Подключаться к mail.acme.dev: порты 465, 587",
			"Подключаться к api.yookassa.ru", "Подключаться к хостам, которые вы укажете в настройках"},
		LangEn: {"Connect to api.acme.dev: port 443", "Connect to mail.acme.dev: ports 465, 587",
			"Connect to api.yookassa.ru", "Connect to the hosts you set in the settings"},
	}
	for lang, lines := range want {
		if got := EgressLines(g, lang); !slices.Equal(got, lines) {
			t.Errorf("%s: got  %q\nwant %q", lang, got, lines)
		}
	}
}

// §9.3: a secret by reference lets the add-on make any request to its hosts on the admin's
// behalf; a secret by value is seen.
func TestSecretLines(t *testing.T) {
	g := Grant{Secrets: []Secret{
		{Name: "partner_token", Hosts: []string{"api.acme.dev"}},
		{Name: "crm_key", Hosts: []string{"api.acme.dev"}, HostSettings: []string{"crm_host"}, Delivery: DeliveryRef},
		{Name: "ws_token", Hosts: []string{"ws.acme.dev"}, Delivery: DeliveryValue},
		{Name: "spare"}}}
	want := map[Lang][]SecretLine{
		LangRu: {{Name: "partner_token", Text: "Делать любые запросы к api.acme.dev от вашего имени с секретом partner_token"},
			{Name: "crm_key", Text: "Делать любые запросы к api.acme.dev и хосту из настройки crm_host от вашего имени с секретом crm_key"},
			{Name: "ws_token", Text: "Видеть значение секрета ws_token"},
			{Name: "spare", Text: "Хранить секрет spare в панели"}},
		LangEn: {{Name: "partner_token", Text: "Make any request to api.acme.dev on your behalf with the secret partner_token"},
			{Name: "crm_key", Text: "Make any request to api.acme.dev and the host of the setting crm_host on your behalf with the secret crm_key"},
			{Name: "ws_token", Text: "See the value of the secret ws_token"},
			{Name: "spare", Text: "Keep the secret spare in the panel"}},
	}
	for lang, lines := range want {
		if got := SecretLines(g, lang); !slices.Equal(got, lines) {
			t.Errorf("%s: got  %+v\nwant %+v", lang, got, lines)
		}
	}
}
