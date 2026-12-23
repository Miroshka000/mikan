import type { Ctx, PageCaller } from "./context.ts";
import { Failure, isCode, passes } from "./error.ts";
import { ANSWER_BODY_MAX } from "./gen/contract.ts";
import { parseObject, readUpTo } from "./http.ts";
import { RawJson, type Body, type Item } from "./inbox.ts";

/**
 * Answers a call from a page. An answer 2xx is the result of the call, up to a mebibyte. Any other
 * is an error with the code of {"code": …} in its body, or http_<status>. Who calls is in
 * ctx.caller, and in the headers Mikan-Page, Mikan-Admin-Ref, Mikan-Role and Accept-Language, which
 * the page cannot set.
 */
export type PageHandler<S extends object = Record<string, unknown>> = (request: Request, ctx: Ctx<S>) => Response | Promise<Response>;

/** The method of a call that is a request itself: panel.fetch() sends it. */
const HTTP = "http";
const CALL_NAME = /^[A-Za-z0-9_.-]{1,64}$/;
const HTTP_METHODS = new Set(["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"]);
const PATH_MAX = 1024;
/** The first segment of the relay's own paths. */
const RESERVED = "mikan";
/** Request takes whole addresses alone; nobody goes to this one. */
const ORIGIN = "http://addon.invalid";

const badRequest = (why: string): Failure => new Failure("bad_request", { cause: new Error(why) });

/** Who opened the page of an item ui.rpc, by the panel's word. */
export function callerOf(ctx: Body): PageCaller {
  const said = (ctx["caller"] ?? {}) as Record<string, unknown>;
  const text = (value: unknown): string => (typeof value === "string" ? value : "");
  return { page: text(ctx["page"]), adminRef: text(said["admin_ref"]), role: text(said["role"]), lang: text(said["lang"]) };
}

/**
 * The request of an item ui.rpc: the one the call spells out when its method is http, or else POST
 * /<method> with the params as its body. The page is in the browser of an admin, so its path is not
 * to be trusted.
 */
export function requestOf(item: Pick<Item, "ctx" | "body">, signal?: AbortSignal): Request {
  const { method: name, params } = item.body;
  if (typeof name !== "string" || !CALL_NAME.test(name)) throw badRequest("the call is not a method with its params");
  let [method, path, body] = ["POST", `/${name}`, params];
  if (name === HTTP) {
    const asked = (typeof params === "object" && params !== null ? params : {}) as Record<string, unknown>;
    if (typeof asked["method"] !== "string" || !HTTP_METHODS.has(asked["method"])) throw badRequest("the HTTP method is not one a page may use");
    [method, path, body] = [asked["method"], String(asked["path"] ?? ""), asked["body"]];
  }
  if (!isSafePath(path)) throw badRequest("the path is not one a page may ask for");
  const headers = new Headers();
  const { page, adminRef, role, lang } = callerOf(item.ctx);
  for (const [header, value] of [["mikan-page", page], ["mikan-admin-ref", adminRef], ["mikan-role", role], ["accept-language", lang]] as const) {
    if (value !== "") headers.set(header, value);
  }
  const init: RequestInit = { method, headers, ...(signal && { signal }) };
  if (body === undefined || (body === null && (method === "GET" || method === "HEAD"))) return new Request(ORIGIN + path, init);
  if (method === "GET" || method === "HEAD") throw badRequest(`a ${method} has no body`);
  headers.set("content-type", "application/json");
  return new Request(ORIGIN + path, { ...init, body: JSON.stringify(body) });
}

/**
 * Tells a path every router reads the same: visible ASCII from one slash, with no dot segments, no
 * escaped slash, backslash, dot or percent, which one router decodes before it routes and another
 * does not, and not the relay's own. A query may follow it.
 */
export function isSafePath(target: string): boolean {
  if (target.length > PATH_MAX || !/^[!-~]*$/.test(target) || /[\\#]/.test(target)) return false;
  const path = target.split("?", 1)[0]!;
  if (!path.startsWith("/") || path.startsWith("//") || /%(2f|5c|2e|25)/i.test(path)) return false;
  let decoded: string;
  try {
    decoded = decodeURIComponent(path);
  } catch {
    return false;
  }
  // eslint-disable-next-line no-control-regex -- the control characters are what it looks for
  if (/[\0-\x1f\x7f]/.test(decoded)) return false;
  const segments = decoded.slice(1).split("/");
  // Some routers fold the case of a path and merge its slashes.
  return !segments.includes(".") && !segments.includes("..") && segments[0]!.trim().toLowerCase() !== RESERVED;
}

/** Makes the answer to the item of the response of the application. */
export async function resultOf(response: Response): Promise<unknown> {
  const { status } = response;
  const body = await readUpTo(response.body, ANSWER_BODY_MAX);
  if (body === undefined) throw new Failure("result_too_large", { cause: new Error("the answer of the page's handler is over the limit of the panel") });
  if (status < 200 || status > 299) throw failureOf(status, body);
  if (body.byteLength === 0) return {};
  const type = (response.headers.get("content-type") ?? "").split(";")[0]!.trim().toLowerCase();
  const isJson = type === "application/json" || type.endsWith("+json");
  const text = decode(body);
  if (text !== undefined && (isJson || type === "") && parses(text)) return new RawJson(text);
  if (text !== undefined && !isJson) return text;
  throw new Failure("bad_result", { cause: new Error(`the application answered ${status} with a body that is neither JSON nor text`) });
}

function decode(body: Uint8Array): string | undefined {
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(body);
  } catch {
    return undefined;
  }
}

function parses(text: string): boolean {
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

/**
 * Reads {code, retry}, {error: {code, retry}} or a problem of RFC 9457 with a code for its detail,
 * as the panel's own refusals are. A body without a code gives http_<status>.
 */
function failureOf(status: number, body: Uint8Array): Failure {
  const said = parseObject(body);
  const inner = (typeof said["error"] === "object" && said["error"] !== null ? said["error"] : {}) as Record<string, unknown>;
  const code = [said["code"], inner["code"], said["detail"]].find(isCode);
  const retry = [said["retry"], inner["retry"]].find((r) => typeof r === "boolean") ?? passes(status, code ?? "");
  return new Failure(code ?? `http_${status}`, { retry, cause: new Error(`the application answered ${status}`) });
}
