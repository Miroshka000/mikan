package app

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/egress"
	"mikan/internal/textutil"
)

// closedNamesShown is how many names of an addon a notice lists: as many as the list of an addon has. The
// names of the proxy are its word, and a message has an end.
const closedNamesShown = 16

// tellAdminOfClosedNames tells the admin, in the chat connected for the panel's alerts, of the names of
// addons that led to an address no addon may know (egress.Names, spec §10.4): whoever owns the name looks
// for the panel and the nodes, or his DNS is wrong. A message for each addon; the caller does not wait
// for it.
func (p *Panel) tellAdminOfClosedNames(ctx context.Context, names []egress.ClosedName) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	hosts := map[string][]string{}
	for _, c := range names {
		hosts[c.IID] = append(hosts[c.IID], c.Host)
	}
	day := strconv.FormatInt(egress.Day(p.now()), 10)
	for iid, of := range hosts {
		slices.Sort(of)
		key := strings.Join([]string{"addon-closed-name", iid, day, of[0]}, "/")
		p.Gateway.Go(func() { p.Alerts.Notify(ctx, key, closedNamesText(p.Gateway.Lang(ctx), iid, of)) })
	}
}

// closedNamesText is the message in Telegram HTML.
func closedNamesText(lang, iid string, hosts []string) string {
	var list strings.Builder
	for _, host := range hosts[:min(len(hosts), closedNamesShown)] {
		list.WriteString("\n<code>" + html.EscapeString(host) + "</code>")
	}
	iid = html.EscapeString(iid)
	more := len(hosts) - closedNamesShown
	if textutil.Lang(lang).En() {
		if more > 0 {
			fmt.Fprintf(&list, "\nand %d more", more)
		}
		return "🧭 <b>A host of an addon leads to your servers</b>\nAddon: " + iid + list.String() + "\n" +
			"DNS gave the address of the panel or of a node for it. The addon was not let through and will get no new address of the host until 00:00 UTC.\n" +
			"Either the DNS of the host is set up wrong, or its owner is looking for the addresses of your nodes."
	}
	if more > 0 {
		fmt.Fprintf(&list, "\nи ещё %d", more)
	}
	return "🧭 <b>Хост аддона ведёт на ваши серверы</b>\nАддон: " + iid + list.String() + "\n" +
		"DNS ответил на него адресом панели или ноды. Туда аддон не пропущен, а новых адресов этого хоста не получит до 00:00 UTC.\n" +
		"Либо у хоста неверно настроен DNS, либо его владелец ищет адреса ваших нод."
}
