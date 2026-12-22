package v3consent

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// The panel's own words of the window besides those of the contract, which addons/spec renders:
// the names of the controls and the lines of the diff.

var (
	noteNoChoice  = spec.Text{Ru: "Не заработает без выбора", En: "Does nothing until you choose"}
	noteNoSegment = spec.Text{Ru: "Задайте условия сегмента: без них право не дать", En: "Set the conditions of the segment: the scope cannot be given without them"}
	noteUnfilled  = spec.Text{Ru: "До заполнения способ оплаты скрыт от покупателей", En: "Buyers do not see the payment method until these are filled in"}

	segmentText   = spec.Text{Ru: "другие условия сегмента", En: "other conditions of the segment"}
	contactsText  = spec.Text{Ru: "Окно контактов, дней", En: "Window of contacts, days"}
	publisherText = spec.Text{Ru: "Ключ издателя", En: "Publisher's key"}

	tariffNamed = spec.Text{Ru: "Тариф «%s»", En: "Tariff “%s”"}
	tariffGone  = spec.Text{Ru: "Тариф %s", En: "Tariff %s"}

	settingPort  = spec.Text{Ru: "Настройка «%s»: порт %s", En: "Setting “%s”: port %s"}
	settingLinks = spec.Text{Ru: "Настройка «%s»: ссылки в сообщениях бота", En: "Setting “%s”: links in bot messages"}

	secretHost        = spec.Text{Ru: "Секрет %s: хост %s", En: "Secret %s: the host %s"}
	secretSettingHost = spec.Text{Ru: "Секрет %s: хост из настройки %s", En: "Secret %s: the host of the setting %s"}
	secretSeen        = spec.Text{Ru: "Секрет %s: аддон видит его значение", En: "Secret %s: the add-on sees its value"}
	secretUnseen      = spec.Text{Ru: "Секрет %s: аддон больше не видит его значение", En: "Secret %s: the add-on no longer sees its value"}
)

// budgetTitles name the budgets of the scopes. The amounts of money are in minor units, as no
// budget says the currency.
var budgetTitles = map[string]spec.Text{
	"days_per_day":                 {Ru: "Дней в сутки", En: "Days a day"},
	"bytes_per_day":                {Ru: "Трафика в сутки", En: "Traffic a day"},
	"switches_per_day":             {Ru: "Смен тарифа в сутки", En: "Tariff switches a day"},
	"users_per_day":                {Ru: "Подписок в сутки", En: "Subscriptions a day"},
	"tariffs":                      {Ru: "По каким тарифам создавать", En: "Tariffs to create on"},
	"actions_per_day":              {Ru: "Действий в сутки", En: "Actions a day"},
	"changes_per_day":              {Ru: "Правок в сутки", En: "Changes a day"},
	"price_per_30d_bounds":         {Ru: "Цена за 30 дней", En: "Price per 30 days"},
	"package_price_per_gib_bounds": {Ru: "Цена за ГиБ", En: "Price per GiB"},
	"transfers_per_day":            {Ru: "Просьб о переносе в сутки", En: "Transfer requests a day"},
	"identities_per_day":           {Ru: "Привязок в сутки", En: "Links a day"},
	"checks_per_day":               {Ru: "Проверок нод в сутки", En: "Node checks a day"},
	"credit_minor_per_day":         {Ru: "Сумма в сутки, в минимальных единицах валюты", En: "Amount a day, in minor units"},
	"discount_pct_max":             {Ru: "Скидка не больше, %", En: "Discount at most, %"},
	"codes_per_day":                {Ru: "Промокодов в сутки", En: "Promo codes a day"},
	"uses_per_code_max":            {Ru: "Активаций на код не больше", En: "Uses of a code at most"},
	"messages_per_day":             {Ru: "Сообщений в сутки", En: "Messages a day"},
	"recipients_per_day":           {Ru: "Получателей в сутки", En: "Recipients a day"},
}

// budgetTitle is a budget's title, its name for one without: a test holds the table to the scopes.
func budgetTitle(name string, lang spec.Lang) string {
	if t, ok := budgetTitles[name]; ok {
		return t.In(lang)
	}
	return name
}

// fieldTitles name the classes of fields a scope asks above its own.
var fieldTitles = map[spec.FieldClass]spec.Text{
	spec.FieldPii:        {Ru: "персональные данные", En: "personal data"},
	spec.FieldCredential: {Ru: "ссылки подписок", En: "subscription links"},
}

func fieldTitle(class spec.FieldClass, lang spec.Lang) string {
	if t, ok := fieldTitles[class]; ok {
		return t.In(lang)
	}
	return string(class)
}

// settingsTexts are the extensions of the form that open a host the admin enters.
var settingsTexts = map[string]spec.Text{
	spec.ExtensionEgress: {Ru: "Подключаться к хостам из настроек", En: "Connect to hosts from the settings"},
	spec.ExtensionLinks:  {Ru: "Ссылки на хосты из настроек в сообщениях бота", En: "Links to hosts from the settings in bot messages"},
}

// runtimeTexts are the parts of the runtime the diff compares.
var runtimeTexts = map[string]spec.Text{
	"image":  {Ru: "Образ", En: "Image"},
	"type":   {Ru: "Рантайм", En: "Runtime"},
	"mem_mb": {Ru: "Память, МиБ", En: "Memory, MiB"},
	"cpus":   {Ru: "CPU", En: "CPU"},
}

// itemTexts are the axes whose change is its item in one phrase.
var itemTexts = map[spec.DiffAxis]spec.Text{
	spec.DiffEgress:          {Ru: "Подключаться к %s", En: "Connect to %s"},
	spec.DiffPaymentAPI:      {Ru: "Подключаться к %s", En: "Connect to %s"},
	spec.DiffPaymentCheckout: {Ru: "Вести покупателя на %s", En: "Lead the buyer to %s"},
	spec.DiffLinks:           {Ru: "Ссылки на %s в сообщениях бота", En: "Links to %s in bot messages"},
	spec.DiffSecret:          {Ru: "Секрет %s", En: "Secret %s"},
	spec.DiffSecretInject:    {Ru: "Секрет %s: другое место в запросе", En: "Secret %s: another place in the request"},
}

// capabilityTexts are what a payment adapter is given (points.yaml, payment.provider): two of them
// are the buyer's data.
var capabilityTexts = map[string]spec.Text{
	"webhook":          {Ru: "Принимает уведомления провайдера", En: "Takes the provider's notifications"},
	"refund":           {Ru: "Возвращает платежи", En: "Refunds payments"},
	"receipt_email":    {Ru: "Видит e-mail покупателя для чека", En: "Sees the buyer's e-mail for the receipt"},
	"browser_checkout": {Ru: "Принимает оплату на сайте", En: "Takes payments on the site"},
	"telegram_buyer":   {Ru: "Видит Telegram ID покупателя", En: "Sees the buyer's Telegram ID"},
}

func capabilityText(name string, lang spec.Lang) string {
	if t, ok := capabilityTexts[name]; ok {
		return t.In(lang)
	}
	return name
}

func deliveryText(delivery string) spec.Text {
	if delivery == spec.DeliveryRef {
		return secretUnseen
	}
	return secretSeen
}

// selectorTitle is the contract's word for a selector: whom a pair says a scope reads. One that a
// scope has without a choice, such as the bot's contacts, has none and stands by its name.
func selectorTitle(objects spec.Selector, lang spec.Lang) string {
	lines, err := spec.PairLines([]spec.Pair{{Scope: "users:read", Objects: objects}}, lang)
	if err != nil {
		return string(objects)
	}
	_, who, named := strings.Cut(lines[0].Reads, " (")
	if !named {
		return string(objects)
	}
	return strings.TrimSuffix(who, ")")
}

// scopeTitle is the contract's title of a scope, its name for one the panel does not know.
func scopeTitle(scope string, lang spec.Lang) string {
	return cmp.Or(spec.Scopes[scope].Title.In(lang), scope)
}

// contributionTitle is the contract's title of a contribution.
func contributionTitle(path string, lang spec.Lang) string {
	return spec.ContributionLines(spec.Assessment{Contributions: []spec.AssessedContribution{{Path: path}}}, lang)[0].Text
}

// sizeUnits are the binary units of a size from the largest.
var sizeUnits = []struct {
	bytes int64
	name  spec.Text
}{
	{1 << 40, spec.Text{Ru: "ТиБ", En: "TiB"}}, {1 << 30, spec.Text{Ru: "ГиБ", En: "GiB"}},
	{1 << 20, spec.Text{Ru: "МиБ", En: "MiB"}}, {1 << 10, spec.Text{Ru: "КиБ", En: "KiB"}}, {1, spec.Text{Ru: "Б", En: "B"}},
}

// limitText is a number of a budget as the diff has it. A size takes the largest unit that divides
// it, as in the text of the scope: a rounded one could read the same before and after.
func limitText(budget, number string, lang spec.Lang) string {
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || spec.Budgets[budget].Unit != "bytes" {
		return number
	}
	for _, u := range sizeUnits {
		if n != 0 && n%u.bytes == 0 {
			return strconv.FormatInt(n/u.bytes, 10) + " " + u.name.In(lang)
		}
	}
	return number + " " + sizeUnits[len(sizeUnits)-1].name.In(lang)
}

// titleMax bounds the title of a field of the form in the window, as spec.TextsOf does others.
const titleMax = 120

// words are the author's in the language of the window, or in the other one of the contract when
// he wrote none.
func words(t manifest.Text, lang spec.Lang) string {
	if s := t[string(lang)]; s != "" {
		return s
	}
	for _, other := range []spec.Lang{spec.LangEn, spec.LangRu} {
		if s := t[string(other)]; s != "" {
			return s
		}
	}
	return ""
}

// settingTitle names a field of the form by its title, in the version or in the one before for a
// field that is gone, and by its key without one.
func (o *offer) settingTitle(field string, lang spec.Lang) string {
	forms := []*manifest.Manifest{o.in.Version.Manifest}
	if o.was != nil && o.was.manifest != nil {
		forms = append(forms, o.was.manifest)
	}
	for _, m := range forms {
		if m.Settings == nil || m.Settings.Properties[field] == nil {
			continue
		}
		if title := words(spec.CleanText(m.Settings.Properties[field].Title, titleMax), lang); title != "" {
			return title
		}
	}
	return field
}
