// The pages of an addon of protocol v3 in the admin panel: what they are and where their frame
// opens, a page's calls to its addon, and the word that a frame left its page.
import { useQuery } from "@tanstack/react-query";
import { BRIDGE_ERRORS, type BridgeAnswers, type BridgeError, type BridgeRequests } from "../../gen/bridge";
import { getLocale } from "../../i18n";
import { api, ApiError, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

export type AddonPages = Schemas["AddonPagesView"];
export type AddonMenuPage = Schemas["AddonMenuPage"];

/** The pages of all addons that stand in the menu. It is on every screen, so it is read once a minute at most. */
export function useAddonMenu(enabled: boolean) {
  return useQuery({
    queryKey: qk.addonMenu,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-menu", { signal })),
    enabled,
    staleTime: 60_000,
  });
}

/** The pages of an addon; a 404 for one without them, and for any of protocol v1 or v2. */
export function useAddonPages(iid: string, enabled: boolean) {
  return useQuery({
    queryKey: qk.addonPages(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/pages", { params: { path: { iid } }, signal })),
    enabled,
    // Each visit asks anew, as an update changes the address of the frame. While a page is open its
    // address stays: another one would load it again under the admin's hands.
    staleTime: Infinity,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    // An addon that is starting has its pages ready within seconds.
    refetchInterval: (q) => (q.state.data?.ready === false ? 5_000 : false),
  });
}

/** What a page gets for a call: the addon's result, its own error without a status, or the panel's refusal with one. */
type PageAnswer = ({ ok: true } & BridgeAnswers["rpc"]) | { ok: false; error: BridgeError };

/** Passes a page's call to its addon. Which page calls and in what language the panel says, not the page. */
export async function callAddonPage(iid: string, page: string, call: BridgeRequests["rpc"], signal: AbortSignal): Promise<PageAnswer> {
  try {
    const answer = await unwrap(api.POST("/api/v1/addon-installs/{iid}/pages/{page}/rpc", { params: { path: { iid, page } }, body: { ...call, lang: getLocale() }, signal }));
    return answer.ok ? { ok: true, result: answer.result } : { ok: false, error: answer.error ?? { code: "failed", retry: false } };
  } catch (e) {
    if (e instanceof ApiError) return { ok: false, error: refusalOf(e) };
    throw e;
  }
}

/** What a code of the panel looks like: a refusal without one may hold a text that is not for the page. */
const CODE = /^[a-z][a-z0-9_]{0,63}$/;

function refusalOf(e: ApiError): BridgeError {
  if (e.status === 0) return { code: "network", ...BRIDGE_ERRORS.network };
  const refusal = { code: CODE.test(e.detail) ? e.detail : "failed", retry: e.status === 429 || e.status >= 500, status: e.status };
  return e.retryAfter > 0 ? { ...refusal, retry_after_s: e.retryAfter } : refusal;
}

/** Writes into the journal that the frame of a page left it. */
export function reportAddonPageLeft(iid: string, page: string) {
  return unwrap(api.POST("/api/v1/addon-installs/{iid}/pages/{page}/left", { params: { path: { iid, page } } }));
}
