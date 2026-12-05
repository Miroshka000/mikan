// What a protocol's row in a node card says under its line: its labels and warnings, a
// listener that failed, a name it shares behind the shared 443, what the automatic fixes see.
// Only when there is something to say: a quiet protocol is one line.
import type { Inbound } from "../../../api/client";
import { TagChips } from "../../../components/tags";
import { Pill } from "../../../components/ui";
import { t, tMaybe } from "../../../i18n";
import { whyLines } from "../../../lib/device-reports";
import { ago } from "../../../lib/format";
import { hopMemoryMB, hopPorts, MAX_HOP_PORTS } from "../../../lib/hop";
import { listenerError } from "../inbound/shared";

const wideRange = (i: Inbound) => hopPorts(i.port) > MAX_HOP_PORTS;
const listenerFailed = (i: Inbound) => i.enabled && i.status === "error" && !!i.error;

/** The automatic fixes have something to say: devices cut off, a dead masking site, their last change. */
function autoSays(i: Inbound): boolean {
  const a = i.auto;
  return (i.enabled && (a.cut_off || a.target_ok === false)) || !!a.last;
}

function hasNotes(i: Inbound): boolean {
  const marks = !!i.shared || wideRange(i) || i.tags.length > 0;
  return marks || listenerFailed(i) || (i.enabled && !!i.sni_clash) || autoSays(i);
}

export function ProtocolNotes({ i, className }: { i: Inbound; className?: string }) {
  if (!hasNotes(i)) return null;
  return (
    <div className={className}>
      <Marks i={i} />
      {listenerFailed(i) ? (
        <p className="mt-1 text-xs text-[var(--berry-600)]" role="alert">
          {listenerError(i.error ?? "")}
        </p>
      ) : null}
      <SNIClashInfo i={i} />
      <AutoInfo i={i} />
    </div>
  );
}

/** One key for every client, a hopping range too wide to keep, and the admin's own labels. */
function Marks({ i }: { i: Inbound }) {
  const ports = hopPorts(i.port);
  if (!i.shared && !wideRange(i) && i.tags.length === 0) return null;
  return (
    <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
      {i.shared ? (
        <span title={t("inbounds.sharedWarn")}>
          <Pill tone="warn">{t("inbounds.sharedKey")}</Pill>
        </span>
      ) : null}
      {wideRange(i) ? (
        <span title={t("inbounds.wideRangeWarn", { n: ports, mb: hopMemoryMB(ports), max: MAX_HOP_PORTS })}>
          <Pill tone="warn">{t("inbounds.wideRange", { n: ports })}</Pill>
        </span>
      ) : null}
      <TagChips tags={i.tags} />
    </div>
  );
}

/** Others of the node that ask for this connection's name behind the shared 443 where the router cannot tell them apart. */
function SNIClashInfo({ i }: { i: Inbound }) {
  const c = i.sni_clash;
  if (!i.enabled || !c) return null;
  return (
    <p className="mt-1 text-xs text-[var(--berry-600)]" role="alert">
      {t(`inbounds.sniClash.${c.fix}`, { with: c.with.join(", ") })}
    </p>
  );
}

/** What the automatic fixes see and last did for a connection. */
function AutoInfo({ i }: { i: Inbound }) {
  const a = i.auto;
  // Cut off on the apps' word: the devices' activity may show nobody cut off at all.
  const byReports = a.reports?.cut_off ? a.reports : undefined;
  return (
    <>
      {i.enabled && a.cut_off ? (
        <div className="mt-1 flex flex-wrap items-center gap-2" role="status">
          {a.blocked > 0 || !byReports ? (
            <Pill tone="warn">{a.reached ? t("inbounds.cutOffOf", { n: a.blocked, total: a.blocked + a.reached }) : t("inbounds.cutOff", { n: a.blocked })}</Pill>
          ) : null}
          {byReports ? <Pill tone="warn">{t("inbounds.reportsCutOff", { n: byReports.blocked, networks: byReports.networks })}</Pill> : null}
          {a.stuck ? <span className="text-xs text-[var(--ink-500)]">{t(`inbounds.stuck.${a.stuck}`)}</span> : null}
        </div>
      ) : null}
      {i.enabled && a.target_ok === false ? (
        <p className="mt-1 text-xs text-[var(--berry-600)]" role="alert">
          {t("inbounds.targetDown", { reason: tMaybe(`inbounds.targetErr.${a.target_error ?? ""}`) ?? a.target_error ?? "" })}
        </p>
      ) : null}
      {a.last ? (
        <div className="mt-1 text-xs text-[var(--ink-500)]">
          <p>
            {t(a.last.kind === "port" ? "inbounds.lastPort" : "inbounds.lastSni", { old: a.last.old, new: a.last.new, ago: ago(a.last.at) })} · {t(`inbounds.reason.${a.last.reason}`)}
          </p>
          {whyLines(a.last.why).map((line) => (
            <p key={line}>{line}</p>
          ))}
        </div>
      ) : null}
    </>
  );
}
