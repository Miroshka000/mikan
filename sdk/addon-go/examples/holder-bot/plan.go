package main

import (
	"fmt"
	"io"
)

// plannedStep is one request of the bot's life, printed by --dry-run.
type plannedStep struct {
	request string
	auth    string
	note    string
}

// requestPlan lists the requests in the order the bot makes them. It is built
// from the same path constants as the code, so the plan cannot drift from it.
func requestPlan() []plannedStep {
	return []plannedStep{
		{"POST " + sessionPath, "Bootstrap mab_… (file)", "handshake -> mat_ for 15 min, renewed at 2/3 (the addons-v3/runtime docs)"},
		{"GET " + settingsPath, "Bearer mat_…", "settings values from the manifest schema (the addons-v3/runtime docs)"},
		{"GET " + botChatsPath, "Bearer mat_…", "staff chats granted on the addon page (the addons-v3/bot docs)"},
		{"POST /bot<n>:mbt_…/getUpdates", "token in path (file)", "long poll of the holder's updates with the mikan field (the addons-v3/bot docs)"},
		{"GET /api/v1/accounts/{account}?expand=" + accountExpand, "Bearer mat_… + Mikan-Interaction", "the whole menu in one request (the addons-v3/bot docs)"},
		{"POST /api/v1/accounts/{account}/invoices", "Bearer + Mikan-Interaction + Idempotency-Key itx:<itx>:<n>", "invoice; its pay_url becomes the pay button (the addons-v3/bot and addons-v3/runtime docs)"},
		{"POST /bot<n>:mbt_…/sendMessage", "token in path", "text with {{mikan:sub_link:<user>}} as a separate token (the addons-v3/bot docs)"},
		{"POST " + pollPath + " {lanes:[events]}", "Bearer mat_…", "bot.notice items with text variables (the addons-v3/bot and addons-v3/runtime docs)"},
		{"POST " + ackPath, "Bearer mat_…", "moves the events cursor after handled notices (the addons-v3/runtime docs)"},
		{"POST " + pollPath + " {lanes:[control]}", "Bearer mat_…", "configure, check, settings.changed, grant.changed, stop (the addons-v3/runtime docs)"},
		{"GET " + settingsPath, "Bearer mat_…", "on settings.changed: the saved values, forced and unchecked saves included; configure only proposed them (the addons-v3/runtime docs)"},
		{"POST " + fmt.Sprintf(replyPathFmt, "{lease}"), "Bearer mat_…", "result of a control item"},
		{"GET <status_url>", "via HTTPS_PROXY", "the check item opens the admin's status page through egress (the addons-v3/proxy docs)"},
	}
}

func printPlan(w io.Writer, cfg config, id manifestIdentity) {
	base := cfg.apiBase
	if base == "" {
		base = dryRunAPIBase
	}
	botBase := cfg.botAPIBase
	if botBase == "" {
		botBase = dryRunAPIBase
	}
	proxy := cfg.egressProxy
	if proxy == "" {
		proxy = "(HTTPS_PROXY not set: the host sets it in the container)"
	}
	fmt.Fprintf(w, "holder-bot %s@%s, dry run: no network, no credential files read\n", id.Ref, id.Version)
	fmt.Fprintf(w, "panel API:      %s\n", base)
	fmt.Fprintf(w, "Bot API proxy:  %s\n", botBase)
	fmt.Fprintf(w, "bootstrap file: %s\n", cfg.bootstrapFile)
	fmt.Fprintf(w, "bot token file: %s\n", cfg.botTokenFile)
	fmt.Fprintf(w, "egress proxy:   %s\n\n", proxy)
	for i, step := range requestPlan() {
		fmt.Fprintf(w, "%2d. %s\n    auth: %s\n    %s\n", i+1, step.request, step.auth, step.note)
	}
}
