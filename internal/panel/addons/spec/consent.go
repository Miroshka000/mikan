package spec

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Lang is a language of the consent window.
type Lang string

// Languages of the contract's texts.
const (
	LangRu Lang = "ru"
	LangEn Lang = "en"
)

// In is the text in a language.
func (t Text) In(lang Lang) string {
	if lang == LangRu {
		return t.Ru
	}
	return t.En
}

// ConsentLine is one permission as the consent window shows it (§4.8).
type ConsentLine struct {
	Scope   string
	Text    string
	Objects Selector
	Danger  Danger
}

// Consent renders the consent texts of an assessed grant, in the grant's order. The selector
// is the one the permission counts as, so a segment on self-written fields reads as all (K2).
func Consent(a Assessment, lang Lang) ([]ConsentLine, error) {
	if lang != LangRu && lang != LangEn {
		return nil, fmt.Errorf("unknown language %q", lang)
	}
	lines := make([]ConsentLine, 0, len(a.Permissions))
	for _, ap := range a.Permissions {
		r := consentRenderer{scope: Scopes[ap.Scope], perm: ap, tier: a.Tier, lang: lang}
		text, err := r.render(r.scope.Consent.In(lang), "")
		if err != nil {
			return nil, fmt.Errorf("%s consent (%s): %w", ap.Scope, lang, err)
		}
		lines = append(lines, ConsentLine{Scope: ap.Scope, Text: text, Objects: ap.Objects, Danger: ap.Danger})
	}
	return lines, nil
}

// placeholderName is what may stand inside braces: {objects}, {refs}, {<limit>}, {pii:…}.
var placeholderName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// consentRenderer fills one scope's template for one permission.
type consentRenderer struct {
	scope Scope
	perm  AssessedPermission
	tier  Tier
	lang  Lang
}

// render fills tmpl; before is the text already written ahead of it, which decides the
// grammatical case of {objects}.
func (r consentRenderer) render(tmpl, before string) (string, error) {
	var b strings.Builder
	for tmpl != "" {
		open := strings.IndexByte(tmpl, '{')
		if open < 0 {
			b.WriteString(tmpl)
			break
		}
		b.WriteString(tmpl[:open])
		end := closingBrace(tmpl, open)
		if end < 0 {
			return "", fmt.Errorf("unclosed { in %q", tmpl)
		}
		out, err := r.placeholder(tmpl[open+1:end], before+b.String())
		if err != nil {
			return "", err
		}
		b.WriteString(out)
		tmpl = tmpl[end+1:]
	}
	return b.String(), nil
}

// closingBrace finds the } that closes the { at open, or -1.
func closingBrace(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// placeholder fills {name} or the conditional part {name:body}.
func (r consentRenderer) placeholder(inner, before string) (string, error) {
	name, body, conditional := strings.Cut(inner, ":")
	if !placeholderName.MatchString(name) {
		return "", fmt.Errorf("bad placeholder {%s}", inner)
	}
	if !conditional {
		return r.value(name, before)
	}
	shown, err := r.shown(name)
	if err != nil || !shown {
		return "", err
	}
	return r.render(body, before)
}

// shown says whether {name:…} is shown: a field class when the permission asks for it, a
// budget when it binds the installation's tier.
func (r consentRenderer) shown(name string) (bool, error) {
	if slices.Contains(r.scope.OptionalFields, FieldClass(name)) {
		return slices.Contains(r.perm.Fields, FieldClass(name)), nil
	}
	limit, ok := r.limit(name)
	if !ok {
		return false, fmt.Errorf("{%s:…} is neither an optional field class nor a limit of the scope", name)
	}
	return len(limit.Tiers) == 0 || slices.Contains(limit.Tiers, r.tier), nil
}

func (r consentRenderer) value(name, before string) (string, error) {
	switch name {
	case "objects":
		return objectsWording(r.perm.Objects, before, r.lang)
	case "refs":
		if len(r.perm.Refs) == 0 {
			return "", fmt.Errorf("{refs} without refs")
		}
		return strings.Join(r.perm.Refs, ", "), nil
	}
	limit, ok := r.limit(name)
	if !ok {
		return "", fmt.Errorf("{%s} is not a placeholder of the scope", name)
	}
	return r.limitValue(limit)
}

func (r consentRenderer) limit(name string) (ScopeLimit, bool) {
	i := slices.IndexFunc(r.scope.Limits, func(l ScopeLimit) bool { return l.Name == name })
	if i < 0 {
		return ScopeLimit{}, false
	}
	return r.scope.Limits[i], true
}

// notSet is what a budget the admin has not set reads as; such a budget allows nothing.
var notSet = Text{Ru: "не заданы", En: "not set"}

// limitValue is the budget the permission asks, or the scope's default, in the budget's unit.
func (r consentRenderer) limitValue(limit ScopeLimit) (string, error) {
	budget := Budgets[limit.Name]
	switch budget.Kind {
	case budgetAllowlist:
		return r.listValue(limit.Name), nil
	case budgetRange:
		return r.rangeValue(limit.Name), nil
	}
	n, ok := r.perm.Limits[limit.Name]
	if !ok {
		if !limit.Default.Set {
			return notSet.In(r.lang), nil
		}
		n = limit.Default.N
	}
	if n < 0 || limit.Max.Set && n > limit.Max.N {
		return "", fmt.Errorf("%s = %d is outside 0..%d", limit.Name, n, limit.Max.N)
	}
	return LimitText(limit.Name, n, r.lang), nil
}

// LimitText is a number of a budget as the window writes it, alone or in the text of its scope: a
// size in the largest unit that divides it, and money in whole units of its currency.
func LimitText(budget string, n int64, lang Lang) string {
	switch Budgets[budget].Unit {
	case unitBytes:
		return formatBytes(n, lang)
	case unitMoney:
		return formatMoney(n, "")
	}
	return strconv.FormatInt(n, 10)
}

func (r consentRenderer) listValue(name string) string {
	ids := r.perm.Lists[name]
	if len(ids) == 0 {
		return notSet.In(r.lang)
	}
	return strings.Join(numberStrings(ids), ", ")
}

func (r consentRenderer) rangeValue(name string) string {
	ranges := r.perm.Ranges[name]
	if len(ranges) == 0 {
		return notSet.In(r.lang)
	}
	out := make([]string, len(ranges))
	for i, pr := range ranges {
		out[i] = rangeText(pr)
	}
	return strings.Join(out, "; ")
}

// byteUnits are binary units from the largest, by language.
var byteUnits = []struct {
	shift uint
	unit  Text
}{
	{40, Text{Ru: "ТиБ", En: "TiB"}}, {30, Text{Ru: "ГиБ", En: "GiB"}},
	{20, Text{Ru: "МиБ", En: "MiB"}}, {10, Text{Ru: "КиБ", En: "KiB"}},
}

// formatBytes writes a size in the largest unit that divides it, so no rounding hides a limit.
func formatBytes(n int64, lang Lang) string {
	for _, u := range byteUnits {
		if n != 0 && n%(1<<u.shift) == 0 {
			return strconv.FormatInt(n>>u.shift, 10) + " " + u.unit.In(lang)
		}
	}
	return strconv.FormatInt(n, 10) + " " + Text{Ru: "Б", En: "B"}.In(lang)
}

// starsCurrency is the one currency the panel counts whole, Telegram Stars; any other, that of the
// balance too, it counts in hundredths, whatever the currency's own smallest unit is.
const starsCurrency = "XTR"

// formatMoney writes an amount in minor units as the admin enters it, in whole units of the
// currency, "" being the balance's: 199, 100.50. In minor units it would read a hundred times over.
func formatMoney(minor int64, currency string) string {
	const inOne = 100
	if currency == starsCurrency {
		return strconv.FormatInt(minor, 10)
	}
	if minor%inOne == 0 {
		return strconv.FormatInt(minor/inOne, 10)
	}
	return fmt.Sprintf("%d.%02d", minor/inOne, minor%inOne)
}

// ruCase is a Russian grammatical case of {objects}.
type ruCase int

const (
	caseNom ruCase = iota
	caseGen
	caseDat
	caseAcc
	// caseNomParen is the nominative in brackets after a list of objects, such as "офферы (все)".
	caseNomParen
)

// ruCaseAfter gives the case of {objects} by the word in front of it. The list is closed on
// purpose: a new template with a word not here fails the test that renders every scope, so its
// author picks the case instead of getting a wrong one.
var ruCaseAfter = map[string]ruCase{
	"Видеть": caseAcc, "на": caseAcc, "включать": caseAcc,
	"трафик": caseDat, "сервиса": caseDat, "панелью": caseDat, "бота": caseDat,
	"у": caseGen, "папку": caseGen, "подписок": caseGen, "устройства": caseGen, "трафика": caseGen,
	"приложений": caseGen, "платежи": caseGen, "баланса": caseGen, "балансы": caseGen, "баланс": caseGen,
	"пополнений": caseGen, "устройств": caseGen, "промокодов": caseGen,
	"офферы": caseNomParen,
}

// objectsText is how a selector reads: Russian by case (nominative, genitive, dative,
// accusative), English bare in brackets and as a phrase elsewhere.
type objectsText struct {
	ru               [4]string
	enShort, enWords string
}

// selectorWording covers the selectors that consent templates put in {objects}; granted,
// bot_contacts and refs are spelled out by their scopes' own texts.
var selectorWording = map[Selector]objectsText{
	SelectorSubject: {[4]string{"собеседник", "собеседника", "собеседнику", "собеседника"},
		"interacting subscriber", "the interacting subscriber"},
	SelectorContacts: {[4]string{"контакты аддона", "контактов аддона", "контактам аддона", "контакты аддона"},
		"add-on's contacts", "the add-on's contacts"},
	SelectorOwn: {[4]string{"созданные аддоном", "созданного аддоном", "созданному аддоном", "созданное аддоном"},
		"created by the add-on", "what the add-on created"},
	SelectorSegment: {[4]string{"сегмент", "подписчиков сегмента", "подписчикам сегмента", "подписчиков сегмента"},
		"segment", "subscribers of the segment"},
	SelectorAll: {[4]string{"все", "всех подписчиков", "всем подписчикам", "всех подписчиков"},
		"all", "all subscribers"},
	SelectorEvent: {[4]string{"участник события", "участника события", "участнику события", "участника события"},
		"event's subscriber", "the subscriber of the event"},
}

// objectsWording spells a selector to fit the text before it.
func objectsWording(sel Selector, before string, lang Lang) (string, error) {
	w, ok := selectorWording[sel]
	if !ok {
		return "", fmt.Errorf("no consent wording for selector %q", sel)
	}
	before = strings.TrimRight(before, " ")
	inBrackets := strings.HasSuffix(before, "(")
	if lang == LangEn {
		if inBrackets {
			return w.enShort, nil
		}
		return w.enWords, nil
	}
	if inBrackets {
		return w.ru[caseNom], nil
	}
	word := before[strings.LastIndexByte(before, ' ')+1:]
	c, ok := ruCaseAfter[word]
	switch {
	case !ok:
		return "", fmt.Errorf("no case of {objects} after %q", word)
	case c == caseNomParen:
		return "(" + w.ru[caseNom] + ")", nil
	}
	return w.ru[c], nil
}
