// How a problem report of mikan's own apps reads in the admin: the app, the device, the logs,
// the first lines of the subscriber's words, and the choices of how long reports are kept.
import type { AppReportItem } from "../../../api/app-reports";
import { t } from "../../../i18n";
import { bytes } from "../../../lib/format";

/** mikan's own apps by the id X-Mikan-App names them with. */
const OWN_APPS = new Map([
  ["mikan", "Mikan"],
  ["kabosu", "Kabosu"],
]);

/** The app a report came from: "mikan/1.5.0" is "Mikan 1.5.0"; anything else as the panel kept it. */
export function reportApp(app: string): string {
  const slash = app.indexOf("/");
  const name = OWN_APPS.get(slash < 0 ? app : app.slice(0, slash));
  if (!name) return app;
  const version = slash < 0 ? "" : app.slice(slash + 1);
  return version ? `${name} ${version}` : name;
}

/** The device a report came from: its own name, else the model and the system the app told; "" when it told nothing. */
export function reportDevice(r: Pick<AppReportItem, "device_name" | "model" | "os" | "os_version">): string {
  if (r.device_name) return r.device_name;
  const system = [r.os, r.os_version].filter(Boolean).join(" ");
  return [r.model, system].filter(Boolean).join(" · ");
}

/** The logs as the list says them: their size, and whether only their end was kept. */
export function reportLogs(size: number, cut: boolean): string {
  if (size <= 0) return t("userDrawer.reports.noLogs");
  return t(cut ? "userDrawer.reports.logsCut" : "userDrawer.reports.logs", { size: bytes(size) });
}

/** The first lines of the subscriber's words, empty ones skipped: what the list shows of them. */
export function reportExcerpt(text: string, lines = 2): string {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .slice(0, lines)
    .join("\n");
}

/**
 * The words and the logs did not come because this session may not see them (support access
 * without the clients' data): a kept report has logs, yet both came empty.
 */
export function reportHidden(r: { text: string; logs: string; logs_size: number }): boolean {
  return r.text === "" && r.logs === "" && r.logs_size > 0;
}

/** How long reports may be kept, in days; 0 turns them off. */
export const REPORT_DAYS = [0, 7, 14, 30, 90];

/** The choices on screen: the presets, and a saved value the API set outside them, in its place. */
export function reportDayChoices(saved: number): number[] {
  return REPORT_DAYS.includes(saved) ? REPORT_DAYS : [...REPORT_DAYS, saved].sort((a, b) => a - b);
}
