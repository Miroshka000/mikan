// WARP's state on a node without its screen: the word for it, what its last check found and why
// it is down, and when a config without Reserved is worth a hint. Pure, so the tests run in node.
import { errorText, type Schemas } from "../../api/client";
import { t, tMaybe } from "../../i18n";
import { fieldErrors } from "../../lib/fields";

type Warp = Schemas["WarpView"];
type WarpCheck = Schemas["WarpCheck"];

/** The panel could not ask: that says nothing about WARP itself. */
export function nodeDown(s: WarpCheck | undefined): boolean {
  return s?.error === "node_unreachable";
}

/** WARP's state in a word, with the tone of its pill: off, not known, working or down. */
export function statusPill(w: Warp): { tone: "off" | "ok" | "bad"; text: string } {
  const s = w.status;
  if (!w.enabled) return { tone: "off", text: t("warp.off") };
  if (!s || nodeDown(s)) return { tone: "off", text: t("warp.unknown") };
  if (s.ok) return { tone: "ok", text: s.warp === "plus" ? "WARP+" : t("warp.works") };
  return { tone: "bad", text: t("warp.down") };
}

/** What the last check found: the address sites see and Cloudflare's data centre, or no way out. */
export function exitText(s: WarpCheck): string {
  return s.ok ? t("warp.exit", { ip: s.ip ?? "", colo: s.colo ?? "" }) : t("warp.downText");
}

/** The last check of WARP that is on, when it failed: its reason is worth showing. */
export function failedCheck(w: Warp): WarpCheck | null {
  const s = w.status;
  return w.enabled && s && !s.ok ? s : null;
}

/** Why WARP is down, in words; a reason the panel has no words for is shown as its code. */
export function whyDown(error: string | undefined, endpoint: string | undefined): string {
  return tMaybe(`warp.why.${error ?? "failed"}`, { endpoint: endpoint ?? "" }) ?? t("warp.whyUnknown", { code: error ?? "" });
}

/** A config without Reserved and WARP on but not working: Cloudflare may be dropping it for that. */
export function noReservedHint(w: Warp): boolean {
  return !!w.no_reserved && w.enabled && !w.status?.ok;
}

/**
 * What the setup form says over its fields when a registration or an import failed: anything no
 * field of it shows, such as Cloudflare's refusal of a registration, which comes at the body, or
 * no answer at all; "" while there is no failure or the key's or the config's field says it.
 */
export function setupRefusal(err: unknown): string {
  if (!err) return "";
  const fields = fieldErrors(err);
  return fields.license || fields.config ? "" : errorText(err);
}
