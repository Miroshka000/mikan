package spec

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// PairLine is a pair as the consent window shows it: what is read and where it can go.
type PairLine struct {
	Reads string
	To    []string
}

// ContributionLine is a contribution that works as the consent window shows it (§8): its path,
// its point's title and its own level, 0 when that is its scopes'.
type ContributionLine struct {
	Point  string
	Text   string
	Danger Danger
}

// InactiveLine is a contribution (Point) or a scope that waits, as the consent window shows it:
// its title, the reason and what the reason means (§3.4).
type InactiveLine struct {
	Point, Scope  string
	Title, Reason string
	Note          string
}

// SecretLine is a secret as the consent window shows it (§9.3).
type SecretLine struct {
	Name, Text string
}

// Texts of the consent window's items other than the scopes'.
var (
	withPersonalData = Text{Ru: "с персональными данными", En: "with personal data"}
	withLinks        = Text{Ru: "со ссылками подписок", En: "with subscription links"}
	linksTo          = Text{Ru: "подписчикам будут приходить ссылки на %s", En: "subscribers will get links to %s"}
	writesTo         = Text{Ru: "%s (изменения)", En: "%s (changes)"}
	connectTo        = Text{Ru: "Подключаться к %s", En: "Connect to %s"}
	onPort           = Text{Ru: "порт", En: "port"}
	onPorts          = Text{Ru: "порты", En: "ports"}
	settingsEgress   = Text{Ru: "Подключаться к хостам, которые вы укажете в настройках", En: "Connect to the hosts you set in the settings"}
	secretByRef      = Text{Ru: "Делать любые запросы к %s от вашего имени с секретом %s", En: "Make any request to %s on your behalf with the secret %s"}
	secretByValue    = Text{Ru: "Видеть значение секрета %s", En: "See the value of the secret %s"}
	secretKept       = Text{Ru: "Хранить секрет %s в панели", En: "Keep the secret %s in the panel"}
	settingHost      = Text{Ru: "хосту из настройки %s", En: "the host of the setting %s"}
	listAnd          = Text{Ru: " и ", En: " and "}
)

// channelTexts are the channels that read the same whatever the grant.
var channelTexts = map[Channel]Text{
	{Kind: ChannelSettingsEgress}:                    {Ru: "хосты из настроек", En: "hosts from the settings"},
	{Kind: ChannelSettingsLinks}:                     {Ru: "подписчикам будут приходить ссылки на хосты из настроек", En: "subscribers will get links to hosts from the settings"},
	{Kind: ChannelMessages, Target: holderScope}:     {Ru: "сообщения бота тем, кто ему писал", En: "bot messages to those who wrote to the bot"},
	{Kind: ChannelMessages, Target: "bot:chats"}:     {Ru: "посты в выданные чаты", En: "posts to granted chats"},
	{Kind: ChannelMessages, Target: RouterTarget}:    {Ru: "ответы бота", En: "bot replies"},
	{Kind: ChannelNotify, Target: "notify.channels"}: {Ru: "уведомления, которые доставляет аддон", En: "notifications the add-on delivers"},
	{Kind: ChannelRoutes, Target: "routes"}:          {Ru: "публичные адреса аддона", En: "the add-on's public addresses"},
	{Kind: ChannelEvents, Target: "events.publish"}:  {Ru: "события для других аддонов", En: "events for other add-ons"},
	{Kind: ChannelFrames, Target: "ui.pages"}:        {Ru: "страницы аддона в админке", En: "the add-on's admin pages"},
	{Kind: ChannelFrames, Target: "ui.slots"}:        {Ru: "слоты аддона в админке", En: "the add-on's admin slots"},
	{Kind: ChannelFrames, Target: "bot.miniapp"}:     {Ru: "Mini App аддона", En: "the add-on's Mini App"},
	{Kind: ChannelAlerts, Target: "alerts:send"}:     {Ru: "алерты вам в панели и в ваши каналы алертов", En: "alerts to you in the panel and to your alert channels"},
}

// messagesTo start the text of a scope's messages to whom its selector names.
var messagesTo = map[string]Text{
	"bot:send":      {Ru: "сообщения бота", En: "bot messages to"},
	"bot:broadcast": {Ru: "рассылка панелью", En: "panel broadcasts to"},
}

// PairLines render the pairs: the read by its scope's title with whom and what it covers, the
// channels by their texts.
func PairLines(pairs []Pair, lang Lang) ([]PairLine, error) {
	out := make([]PairLine, 0, len(pairs))
	for _, p := range pairs {
		read, err := readText(p, lang)
		if err != nil {
			return nil, err
		}
		line := PairLine{Reads: read, To: make([]string, 0, len(p.To))}
		for _, c := range p.To {
			text, err := ChannelText(c, lang)
			if err != nil {
				return nil, err
			}
			line.To = append(line.To, text)
		}
		out = append(out, line)
	}
	return out, nil
}

// readText is what a pair reads: «Подписки: чтение (все, с персональными данными)».
func readText(p Pair, lang Lang) (string, error) {
	s, ok := Scopes[p.Scope]
	if !ok {
		return "", fmt.Errorf("unknown scope %q", p.Scope)
	}
	who, err := readObjects(p, lang)
	if err != nil {
		return "", err
	}
	var covers []string
	if who != "" {
		covers = append(covers, who)
	}
	fields := append([]FieldClass{s.BaseFields}, p.Fields...)
	if slices.Contains(fields, FieldPii) {
		covers = append(covers, withPersonalData.In(lang))
	}
	if slices.Contains(fields, FieldCredential) {
		covers = append(covers, withLinks.In(lang))
	}
	if len(covers) == 0 {
		return s.Title.In(lang), nil
	}
	return s.Title.In(lang) + " (" + strings.Join(covers, ", ") + ")", nil
}

// readObjects names whom a read covers, in brackets after the title; the scopes of bot
// contacts and granted chats spell it in their titles.
func readObjects(p Pair, lang Lang) (string, error) {
	if p.Objects == SelectorRefs {
		return strings.Join(p.Refs, ", "), nil
	}
	if _, ok := selectorWording[p.Objects]; !ok {
		return "", nil
	}
	return objectsWording(p.Objects, "(", lang)
}

// ChannelText is how the consent window names a channel.
func ChannelText(c Channel, lang Lang) (string, error) {
	if text, ok := channelTexts[c]; ok {
		return text.In(lang), nil
	}
	switch c.Kind {
	case ChannelEgress:
		return c.Target, nil
	case ChannelLinks:
		return fmt.Sprintf(linksTo.In(lang), c.Target), nil
	case ChannelContribution:
		return contributionTitle(c.Target, lang), nil
	case ChannelWrites:
		if s, ok := Scopes[c.Target]; ok {
			return fmt.Sprintf(writesTo.In(lang), s.Title.In(lang)), nil
		}
	case ChannelMessages:
		if start, ok := messagesTo[c.Target]; ok {
			who, err := objectsWording(c.Objects, start.In(lang), lang)
			return start.In(lang) + " " + who, err
		}
	}
	return "", fmt.Errorf("no consent text for channel %s", c)
}

// ContributionLines render the contributions that work, in the grant's order.
func ContributionLines(a Assessment, lang Lang) []ContributionLine {
	out := make([]ContributionLine, 0, len(a.Contributions))
	for _, c := range a.Contributions {
		out = append(out, ContributionLine{Point: c.Path, Text: contributionTitle(c.Path, lang), Danger: c.Danger})
	}
	return out
}

// InactiveLines render what waits with the reason's text of points.yaml: a phase not open
// yet starts working in a later version, with a consent of its own (§3.4).
func InactiveLines(a Assessment, lang Lang) []InactiveLine {
	out := make([]InactiveLine, 0, len(a.Inactive))
	for _, in := range a.Inactive {
		line := InactiveLine{Point: in.Point, Scope: in.Scope, Reason: in.Reason, Note: InactiveReasons[in.Reason].In(lang)}
		if in.Scope != "" {
			line.Title = scopeTitle(in.Scope, lang)
		} else {
			line.Title = contributionTitle(in.Point, lang)
		}
		out = append(out, line)
	}
	return out
}

// plainPath is a path of contributes as the panel's own read: dotted lowercase keys.
var plainPath = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// maxPlainPath is the longest path the window shows as it is.
const maxPlainPath = 64

// unknownContribution names a path of contributes the window does not show as it is.
var unknownContribution = Text{Ru: "Неизвестный вклад", En: "Unknown contribution"}

// contributionTitle names a path of contributes by its point's title, with the path for a
// part: events.subscribe and events.publish are both of events. A path the panel does not
// know comes from a manifest the schema did not check (Р3), so it reads as itself only when
// plain: no words of the manifest's own, no bidi marks.
func contributionTitle(path string, lang Lang) string {
	c, known := Contributions[path]
	switch {
	case known && c.Part != "":
		return Points[c.Point].Title.In(lang) + " (" + path + ")"
	case known:
		return Points[c.Point].Title.In(lang)
	case len(path) <= maxPlainPath && plainPath.MatchString(path):
		return path
	}
	return unknownContribution.In(lang)
}

// scopeTitle is a scope's title, its name for a scope the panel does not know.
func scopeTitle(name string, lang Lang) string {
	if s, ok := Scopes[name]; ok {
		return s.Title.In(lang)
	}
	return name
}

// EgressLines render where the addon connects: the hosts of egress with their ports, a payment
// adapter's api_hosts and the hosts of settings fields with x-mikan-egress (§10.4).
func EgressLines(g Grant, lang Lang) []string {
	var out []string
	for _, r := range g.Egress {
		out = append(out, withPorts(fmt.Sprintf(connectTo.In(lang), r.Host), r.Ports, lang))
	}
	for _, h := range g.Payment.API {
		out = append(out, fmt.Sprintf(connectTo.In(lang), h))
	}
	if slices.Contains(g.SettingsExtensions, ExtensionEgress) {
		ports := slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Values(g.SettingsPorts))...)))
		out = append(out, withPorts(settingsEgress.In(lang), slices.Compact(ports), lang))
	}
	return out
}

// withPorts names the ports after the text, none when they are not known.
func withPorts(text string, ports []int, lang Lang) string {
	switch len(ports) {
	case 0:
		return text
	case 1:
		return text + ": " + onPort.In(lang) + " " + strconv.Itoa(ports[0])
	}
	return text + ": " + onPorts.In(lang) + " " + strings.Join(numberStrings(ports), ", ")
}

// SecretLines render the secrets (§9.3): by reference the addon can make any request to the
// secret's hosts on the admin's behalf, and by value it sees the secret.
func SecretLines(g Grant, lang Lang) []SecretLine {
	out := make([]SecretLine, 0, len(g.Secrets))
	for _, s := range g.Secrets {
		hosts := slices.Clone(s.Hosts)
		for _, f := range s.HostSettings {
			hosts = append(hosts, fmt.Sprintf(settingHost.In(lang), f))
		}
		var text string
		switch {
		case s.delivery() == DeliveryValue:
			text = fmt.Sprintf(secretByValue.In(lang), s.Name)
		case !s.hasHosts():
			text = fmt.Sprintf(secretKept.In(lang), s.Name)
		default:
			text = fmt.Sprintf(secretByRef.In(lang), joinWithAnd(hosts, lang), s.Name)
		}
		out = append(out, SecretLine{Name: s.Name, Text: text})
	}
	return out
}

// joinWithAnd lists items as «a, b и c».
func joinWithAnd(items []string, lang Lang) string {
	if len(items) == 1 {
		return items[0]
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + listAnd.In(lang) + items[last]
}
