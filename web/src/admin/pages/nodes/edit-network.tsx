// The «Сеть» tab of a node's settings: its channel, its ports 80 and 443 with the SNI router and
// its routes, the page for strangers, who reaches its API and its server, and its IPv6.
import { Link } from "@tanstack/react-router";
import { PencilRuler } from "lucide-react";
import { useSettings, useSpeedTests } from "../../../api/hooks";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { Button, Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import type { FrontPage, TabProps } from "./edit-model";
import { EGRESS_IP_VERSIONS, nodeIPv6, type EgressIPVersion } from "./ipv6-fields";
import { SniSummary } from "./sni-summary";

/** A speed test gives bit/s; the channel is in Mbit/s. */
const BPS_PER_MBPS = 1_000_000;

/** The pages for strangers in the order the choice shows them; "" is none. */
const PAGES: FrontPage[] = ["", "maintenance", "cats", "custom"];

export function NetworkTab(p: TabProps) {
  return (
    <>
      <ChannelFields {...p} />
      {p.node.local ? null : <RedirectField {...p} />}
      <RouterFields {...p} />
      <FrontPageField {...p} />
      {p.node.local ? null : <LockdownFields {...p} />}
      <OwnPortsField {...p} />
      <IPv6Fields {...p} />
    </>
  );
}

/** The fair share of the node's channel, with the width from its last speed test a click away. */
function ChannelFields({ form, edit, errors, node }: TabProps) {
  const tests = useSpeedTests(node.id);
  const measured = Math.floor((tests.data?.[0]?.down_bps ?? 0) / BPS_PER_MBPS);
  return (
    <div className="dr-sec">
      {/* The channel is needed for the share: its refusal may go with the switch. */}
      <SwitchRow className="pt-0" label={t("nodes.fairShare")} sub={t("nodes.fairShareHint")} checked={form.fair_share} onChange={(v) => edit({ fair_share: v }, "fair_share", "channel_mbps")} />
      <Field label={t("nodes.channel")} htmlFor="e-channel" hint={form.fair_share ? t("nodes.channelHint") : t("nodes.channelHintOff")} error={errors.channel_mbps}>
        <div className="flex flex-wrap items-center gap-2">
          <label className="input-unit max-w-[180px] flex-1">
            <input id="e-channel" className="input" inputMode="numeric" value={form.channel} onChange={(e) => edit({ channel: e.target.value }, "channel_mbps")} aria-invalid={!!errors.channel_mbps} />
            <span>{t("tariffs.mbps")}</span>
          </label>
          {measured > 0 && String(measured) !== form.channel ? (
            <Button size="sm" variant="ghost" onClick={() => edit({ channel: String(measured) }, "channel_mbps")}>
              {t("nodes.channelFromTest", { n: measured })}
            </Button>
          ) : null}
        </div>
      </Field>
      {form.fair_share && !node.fair_share ? <p className="text-xs text-[var(--honey-600)]">{t("nodes.fairShareReconnect")}</p> : null}
    </div>
  );
}

function RedirectField({ form, edit, node }: TabProps) {
  return (
    <div className="dr-sec">
      <SwitchRow className="pt-0" label={t("nodes.httpRedirect")} sub={t("nodes.httpRedirectHint")} checked={form.http_redirect} onChange={(v) => edit({ http_redirect: v }, "http_redirect")} />
      {node.http_redirect && node.redirect_error ? (
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {t("nodes.httpRedirectBusy", { error: node.redirect_error })}
        </p>
      ) : null}
    </div>
  );
}

/** The shared 443: the router, REALITY protocols sharing a name, and where each name goes. */
function RouterFields({ form, edit, node }: TabProps) {
  return (
    <div className="dr-sec">
      <SwitchRow className="pt-0" label={t("nodes.sniRouter")} sub={t("nodes.sniRouterHint")} checked={form.sni_router} onChange={(v) => edit({ sni_router: v }, "sni_router")} />
      {node.sni_router && node.router_error ? (
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {t("nodes.sniRouterBusy", { error: node.router_error })}
        </p>
      ) : null}
      {form.sni_router ? (
        <>
          <SwitchRow label={t("nodes.sniByKey")} sub={t("nodes.sniByKeyHint")} checked={form.sni_by_key} onChange={(v) => edit({ sni_by_key: v }, "sni_by_key")} />
          <SniSummary node={node} page={form.front_page} />
        </>
      ) : null}
    </div>
  );
}

/** A page as a choice of the switch, which takes no empty value. */
type PageChoice = Exclude<FrontPage, ""> | "none";
const choiceOf = (page: FrontPage): PageChoice => page || "none";

/** A page's name on the choice: short, so four of them fit the drawer; the admin's own site by its full name. */
function pageLabel(page: FrontPage): string {
  return page === "custom" ? t("settings.site.option.custom") : t(`settings.site.short.${choiceOf(page)}`);
}

/** The page strangers get from the node; the admin's own site once one is built, and the way to the panel-wide choice. */
function FrontPageField({ form, edit, errors, start }: TabProps) {
  const settings = useSettings();
  const built = settings.data?.site_page;
  // The admin's own site is offered once there is one, or where it is chosen already: as the
  // settings' rows of the nodes do.
  const options = PAGES.filter((page) => page !== "custom" || built || start.front_page === "custom").map((page) => ({ value: choiceOf(page), label: pageLabel(page) }));
  return (
    <div className="dr-sec">
      <Field label={t("nodes.frontPage")} hint={form.sni_router ? `${t("nodes.edit.frontPageHint")} ${t("nodes.frontPageRouter")}` : t("nodes.edit.frontPageHint")} error={errors.front_page}>
        <div className="max-w-full overflow-x-auto">
          <Segmented<PageChoice> label={t("nodes.frontPage")} value={choiceOf(form.front_page)} onChange={(v) => edit({ front_page: v === "none" ? "" : v }, "front_page")} options={options} />
        </div>
      </Field>
      {built === false ? (
        <div className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-2">
          <span className="text-xs text-[var(--ink-500)]">{t("nodes.edit.siteMissing")}</span>
          <Link to="/settings/site-builder" className="btn btn-glass btn-sm">
            <PencilRuler size={16} aria-hidden /> {t("settings.site.builder")}
          </Link>
        </div>
      ) : null}
      <Link to="/settings" search={{ tab: "security" }} hash="site" className="link-btn text-[13px]">
        {t("nodes.edit.frontPageAll")}
      </Link>
    </div>
  );
}

/** The node's API for the panel's addresses only; the field stays while it holds an error. */
function LockdownFields({ form, edit, errors, node }: TabProps) {
  return (
    <div className="dr-sec">
      <SwitchRow className="pt-0" label={t("nodes.apiLockdown")} sub={t("nodes.apiLockdownHint")} checked={form.api_lockdown} onChange={(v) => edit({ api_lockdown: v }, "api_lockdown")} />
      {form.api_lockdown || errors.api_allow ? (
        <Field label={t("nodes.apiAllow")} htmlFor="e-api-allow" hint={t("nodes.apiAllowHint")} error={errors.api_allow}>
          <input
            id="e-api-allow"
            className="input mono"
            value={form.api_allow}
            onChange={(e) => edit({ api_allow: e.target.value }, "api_allow")}
            placeholder="203.0.113.5, 198.51.100.0/24"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={!!errors.api_allow}
          />
        </Field>
      ) : null}
      {node.api_lockdown && node.api_lock_error ? (
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {t("nodes.apiLockFailed", { error: node.api_lock_error })}
        </p>
      ) : null}
    </div>
  );
}

function OwnPortsField({ form, edit, errors, node }: TabProps) {
  return (
    <div className="dr-sec">
      <Field label={t("nodes.ownPorts")} htmlFor="e-own-ports" hint={node.local ? t("nodes.ownPortsHintLocal") : t("nodes.ownPortsHint")} error={errors.own_ports}>
        <input
          id="e-own-ports"
          className="input mono"
          value={form.own_ports}
          onChange={(e) => edit({ own_ports: e.target.value }, "own_ports")}
          placeholder="53, 853"
          autoComplete="off"
          spellCheck={false}
          aria-invalid={!!errors.own_ports}
        />
      </Field>
    </div>
  );
}

const egressLabel = (v: EgressIPVersion) => (v === "dual" ? t("nodes.edit.ipv6.dual") : t(`inbounds.hosts.ipVersions.${v}`));

/** The node's IPv6, on a panel whose server reports it: what the node found, the address for clients, how it goes out. */
function IPv6Fields({ form, edit, errors, start, node }: TabProps) {
  if (!nodeIPv6(start).supported) return null;
  const v6 = nodeIPv6(node);
  return (
    <div className="dr-sec">
      <div className="switch-row-title mb-1">{t("nodes.edit.ipv6.title")}</div>
      <div className="switch-row-sub mb-3">
        <p>{v6.ok ? t("nodes.edit.ipv6.ok") : v6.detected ? t("nodes.edit.ipv6.noRoute") : t("geo.services.noV6")}</p>
        {v6.detected ? <p className="mono mt-1 break-all">{t("nodes.edit.ipv6.detected", { ip: v6.detected })}</p> : null}
      </div>
      <Field label={t("nodes.edit.ipv6.host")} htmlFor="e-ipv6-host" hint={t("nodes.edit.ipv6.hostHint")} error={errors.ipv6_host}>
        <input
          id="e-ipv6-host"
          className="input mono"
          value={form.ipv6_host}
          onChange={(e) => edit({ ipv6_host: e.target.value }, "ipv6_host")}
          placeholder={v6.detected || "2001:db8::10"}
          autoComplete="off"
          spellCheck={false}
          aria-invalid={!!errors.ipv6_host}
        />
      </Field>
      <Field label={t("nodes.edit.ipv6.egress")} htmlFor="e-egress" hint={t("nodes.edit.ipv6.egressHint")} error={errors.egress_ip_version}>
        <Select
          id="e-egress"
          className="input max-w-[320px]"
          value={form.egress_ip_version}
          onChange={(e) => edit({ egress_ip_version: EGRESS_IP_VERSIONS.find((v) => v === e.target.value) ?? "dual" }, "egress_ip_version")}
          aria-invalid={!!errors.egress_ip_version}
        >
          {EGRESS_IP_VERSIONS.map((v) => (
            <option key={v} value={v}>
              {egressLabel(v)}
            </option>
          ))}
        </Select>
      </Field>
    </div>
  );
}
