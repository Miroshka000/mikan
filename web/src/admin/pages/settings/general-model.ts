// What the updates card reads off the updates view: the pill beside the release the panel
// runs, whether an update the admin asked for is under way, and the host updater's last run.
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { ago } from "../../../lib/format";
import { serverNow } from "../../../lib/now";

type UpdatesView = Schemas["UpdatesView"];

/** A request the host has not taken in this many seconds is stale (settings.updatesStale). */
const REQUEST_STALE_SEC = 120;

/** The pill beside the running release: the release it can update to, the newest one it cannot reach, or that it runs the latest; else why there is no latest. */
export function releasePill(v: Pick<UpdatesView, "available" | "unreachable" | "latest" | "newest" | "error" | "checked_at">): { tone: "ok" | "warn" | "off"; text: string } {
  if (v.available) return { tone: "warn", text: t("settings.updatesOut", { v: v.latest }) };
  if (v.unreachable && v.newest) return { tone: "warn", text: t("settings.updatesOut", { v: v.newest }) };
  if (v.latest) return { tone: "ok", text: t("settings.updatesLatest") };
  if (v.error === "no_release") return { tone: "off", text: t("settings.updatesNoRelease") };
  return { tone: "off", text: v.checked_at ? t("settings.updatesUnknown") : t("settings.updatesNever") };
}

/** Whether the card waits for an update (asked for and not taken yet, or running on the host), and whether the host has let the request go stale. */
export function updateWait(v: Pick<UpdatesView, "requested_at" | "host">, now = serverNow()): { waiting: boolean; stale: boolean } {
  const running = v.host?.state === "running";
  return {
    waiting: v.requested_at > 0 || running,
    // requested_at is the server's time: its clock says whether the request is two minutes old.
    stale: v.requested_at > 0 && !running && now / 1000 - v.requested_at > REQUEST_STALE_SEC,
  };
}

/** The host updater's last run in words: the release it could not put and the first line of why, or the one it put and when. */
export function lastRunText(host: Schemas["HostStatus"], latest: string): string {
  if (host.state === "failed") return t("settings.updatesLastFailed", { v: host.version || latest, from: host.from, e: host.error.split("\n")[0] ?? "" });
  return t("settings.updatesLastOk", { v: host.version, from: host.from, ago: host.at ? ago(host.at) : "" });
}

/** What an update that went through left for the admin to do, as an addon that did not start: the host says it in the error of a run that is ok. Empty when there is nothing. */
export function lastRunWarning(host: Schemas["HostStatus"]): string {
  const left = host.state === "ok" ? host.error.trim() : "";
  return left && t("settings.updatesLastWarning", { e: left });
}
