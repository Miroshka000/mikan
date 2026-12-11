// The way the bot reaches Telegram as the route card edits it: the nodes that can carry it, the
// route in words, whether an edit can be saved, and the body of its save; and a failed save as the
// token's card and the route's show it.
import { ApiError, errorText, type Schemas } from "../../../api/client";
import { t } from "../../../i18n";

export type RouteMode = Schemas["TelegramRoute"]["mode"];

type Route = Schemas["TelegramRoute"];

type Node = Schemas["NodeInfo"];

/** The route as the card edits it: the mode, the node picked (0 for none) and a new proxy address typed. */
export type RouteEdit = { mode: RouteMode; picked: number; proxy: string };

// A node opens the tunnel to Telegram since 0.4.2; dev builds and nodes not heard from yet
// are given the benefit of the doubt (the check on saving tells).
export function tunnels(version?: string): boolean {
  const m = /^(\d+)\.(\d+)\.(\d+)/.exec(version ?? "");
  if (!m) return true;
  const [a, b, c] = [Number(m[1]), Number(m[2]), Number(m[3])];
  return a > 0 || b > 4 || (b === 4 && c >= 2);
}

/**
 * The node the form sends, 0 for none. Only a node of the list can be chosen. A saved route may
 * still name a node deleted since: React would show the first option for it while the form sent
 * the old id.
 */
export function pickedNode(remote: readonly Node[], nodeId: number): number {
  return remote.some((n) => n.id === nodeId && tunnels(n.version)) ? nodeId : 0;
}

/** A node's name; one the list no longer has is said by its number. */
function nodeName(remote: readonly Node[], id?: number): string {
  return remote.find((n) => n.id === id)?.name ?? `#${id}`;
}

/** The route the bot takes now, as saved, in words. */
export function routeNowText(saved: Route, remote: readonly Node[]): string {
  if (saved.mode === "node") return t("telegram.routeNowNode", { name: nodeName(remote, saved.node_id) });
  if (saved.mode === "proxy") return t("telegram.routeNowProxy", { proxy: saved.proxy ?? "" });
  return t("telegram.routeNowDirect");
}

/** The route a save took, for its toast: the node's name, the proxy's address, or the word for direct. */
export function routeHow(route: Route, remote: readonly Node[]): string {
  if (route.mode === "node") return nodeName(remote, route.node_id);
  if (route.mode === "proxy") return route.proxy ?? "";
  return t("telegram.routeDirectShort");
}

/** Whether the edit differs from the saved route: another mode, another node, or a proxy typed. */
export function routeChanged({ mode, picked, proxy }: RouteEdit, saved: Route): boolean {
  return mode !== saved.mode || (mode === "node" && picked !== (saved.node_id ?? 0)) || (mode === "proxy" && proxy.trim() !== "");
}

/** Whether the edit has what its mode needs: a node picked, or a proxy typed or saved before. */
export function routeReady({ mode, picked, proxy }: RouteEdit, saved: Route): boolean {
  return mode === "direct" || (mode === "node" && picked > 0) || (mode === "proxy" && (proxy.trim() !== "" || !!saved.proxy));
}

/** The route the save sends; a proxy left empty keeps the saved one. */
export function routeBody({ mode, picked, proxy }: RouteEdit): NonNullable<Schemas["PatchTelegramInputBody"]["route"]> {
  if (mode === "node") return { mode, node_id: picked };
  if (mode === "proxy") return { mode, ...(proxy.trim() ? { proxy: proxy.trim() } : {}) };
  return { mode };
}

/** A failed save as a card shows it under its field: the first field the API refused, else the error in words. */
export function fieldOrErrorText(err: unknown): string {
  return err instanceof ApiError && Object.keys(err.fields).length ? (Object.values(err.fields)[0] ?? "") : errorText(err);
}
