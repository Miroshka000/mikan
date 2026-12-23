import createClient, { type Middleware } from "openapi-fetch";
import { t, tMaybe } from "../i18n";
import { noteServerDate } from "../lib/now";
import type { components, paths } from "./schema";

export type Schemas = components["schemas"];
export type User = Schemas["UserView"];
export type Tariff = Schemas["TariffView"];
export type Inbound = Schemas["InboundView"];
export type Preset = Schemas["Info"];
export type ProtocolSchema = Schemas["ProtocolSchema"];
export type SchemaField = Schemas["SchemaField"];
export type NodeMode = Schemas["NodeInfo"]["mode"];
export type ClientFormats = Schemas["ClientFormats"];
export type NodeProfile = Schemas["NodeProfileView"];
export type ProfileItem = Schemas["ProfileItem"];
export type SubSnippet = Schemas["SubSnippetView"];
export type Overview = Schemas["OverviewOutputBody"];
export type TrafficPoint = Schemas["TrafficPoint"];
export type UserState = User["state"];

// The server injects <base href="/<secret>/">; everything is relative to it.
const base = new URL("./", document.baseURI);
export const basePath = base.pathname.replace(/\/$/, "");

/** A WebSocket address of an API path (the terminal): the page's own origin and secret path. */
export function wsUrl(path: string): string {
  return base.origin.replace(/^http/, "ws") + basePath + path;
}

let csrfToken = "";
/** The admin whose session the token is of; 0 for a support operator's. */
let csrfAdmin = 0;

/**
 * The CSRF token of the session the page works in, as the panel last gave it, and the admin
 * the session is of (none for a support operator). Every read of the admin's or the
 * operator's own data sets it: a sign-in in another tab gives the browser a new session.
 */
export function setCsrf(token: string, admin = 0) {
  csrfToken = token;
  csrfAdmin = admin;
}

export class ApiError extends Error {
  status: number;
  detail: string;
  fields: Record<string, string>;
  /** The code the API sent for a field ("routes_servers"): what a form compares, not the text,
   * which changes with the language and the translation. */
  codes: Record<string, string>;
  /** The value the API sent with a field's error, such as the line of a bad rule. */
  values: Record<string, unknown>;
  /** Every detail's text in the API's order, several per field too (what a node is used by). */
  messages: string[];
  /** Every detail that names a field, in the API's order: a field may have several, each with its value. */
  refusals: { field: string; code: string; value: unknown; text: string }[];
  retryAfter: number;

  constructor(status: number, body: unknown, retryAfter = 0) {
    const b = (body ?? {}) as Schemas["ErrorModel"];
    super(b.detail || b.title || `HTTP ${status}`);
    this.status = status;
    this.detail = b.detail ?? "";
    this.retryAfter = retryAfter;
    this.fields = {};
    this.codes = {};
    this.values = {};
    this.messages = [];
    this.refusals = [];
    // The API sends codes ("port_in_use") with an optional value; texts live in i18n.
    for (const e of b.errors ?? []) {
      const text = apiMessage(e.message ?? "", e.value);
      this.messages.push(text);
      if (!e.location) continue;
      const field = e.location.replace(/^body\./, "");
      this.fields[field] = text;
      this.codes[field] = e.message ?? "";
      this.values[field] = e.value;
      this.refusals.push({ field, code: e.message ?? "", value: e.value, text });
    }
  }
}

/** What a code the server sends (a failed payment, import, backup or source read) says, in words; a code with no text as is. */
export function apiCodeText(code: string): string {
  return tMaybe(`errors.api.${code}`) ?? code;
}

function apiMessage(code: string, value: unknown): string {
  return tMaybe(`errors.api.${code}`, { value: typeof value === "string" || typeof value === "number" ? value : "" }) ?? code;
}

// The changes sent under an admin's session, each with a copy to send again (resentWithNewToken).
const resendable = new WeakMap<Request, Request>();

const session: Middleware = {
  onRequest({ request }) {
    if (request.method === "GET" || request.method === "HEAD") return request;
    if (csrfToken) request.headers.set("X-CSRF-Token", csrfToken);
    if (csrfAdmin) resendable.set(request, request.clone());
    return request;
  },
  async onResponse({ response, request, options }) {
    const again = resendable.get(request);
    const answer = (again && (await resentWithNewToken(response, again, options.fetch))) || response;
    if (answer.status === 401 && !request.url.endsWith("/auth/login")) {
      window.dispatchEvent(new Event("mikan:unauthorized"));
    }
    return answer;
  },
};

/**
 * A change the panel refused for its CSRF token, sent once more with the token of the session
 * read anew: a sign-in in another tab gives the browser's cookie a new session while this page
 * still holds the old one's token. Only under a session of the same admin, and only with a
 * token other than the one sent: a refusal for another origin stays.
 */
async function resentWithNewToken(response: Response, again: Request, send: typeof fetch): Promise<Response | undefined> {
  if (response.status !== 403 || !(await refusedForToken(response))) return undefined;
  const me = (await api.GET("/api/v1/auth/me")).data;
  if (!me || me.admin.id !== csrfAdmin || me.csrf_token === again.headers.get("X-CSRF-Token")) return undefined;
  setCsrf(me.csrf_token, me.admin.id);
  again.headers.set("X-CSRF-Token", me.csrf_token);
  return send(again);
}

/** Whether a 403 is the panel's refusal of the CSRF token; read from a copy, as the caller reads the answer. */
async function refusedForToken(response: Response): Promise<boolean> {
  // A body that is not JSON (a proxy's page) is no refusal of the panel's.
  const body: unknown = await response.clone().json().catch(() => undefined);
  return typeof body === "object" && body !== null && "detail" in body && body.detail === "csrf";
}

// The server's clock, from the Date of its answers: its times are compared with it (lib/now.ts).
const clock: Middleware = {
  onResponse({ response }) {
    noteServerDate(response.headers.get("Date"));
    return response;
  },
};

export const api = createClient<paths>({ baseUrl: base.origin + basePath });
api.use(session, clock);

type Result<T> = { data?: T; error?: unknown; response: Response };

export async function unwrap<T>(p: Promise<Result<T>>): Promise<T> {
  let res: Result<T>;
  try {
    res = await p;
  } catch (e) {
    throw new ApiError(0, { detail: unansweredWhy(e) });
  }
  if (!res.response.ok) {
    throw new ApiError(res.response.status, res.error, Number(res.response.headers.get("Retry-After") ?? 0));
  }
  return res.data as T;
}

/**
 * Why a request got no answer: its time ran out (AbortSignal.timeout), it was called off, or
 * the panel could not be reached. Told apart because a change whose time ran out may still
 * have been made, while one that never reached the panel was not.
 */
function unansweredWhy(e: unknown): "timeout" | "aborted" | "network" {
  const name = e instanceof Error ? e.name : "";
  if (name === "TimeoutError") return "timeout";
  return name === "AbortError" ? "aborted" : "network";
}

/**
 * Whether a failed read is asked again (the queries' retry): twice at most, and never one the
 * panel refused for the request itself (4xx). Asked again, a 400 or 422 is refused the same,
 * and a 429 only waits less than the Retry-After it was given.
 */
export function worthRetry(failures: number, e: unknown): boolean {
  if (e instanceof ApiError && e.status >= 400 && e.status < 500) return false;
  return failures < 2;
}

/** Human-readable message for errors the UI does not handle specially. */
export function errorText(e: unknown): string {
  if (!(e instanceof ApiError)) return t("errors.generic");
  if (e.status === 0) return unansweredText(e.detail);
  if (e.status === 503 && e.detail === "no_free_slots") return t("errors.noSlots");
  if (e.status === 503) return t("errors.nodeDown");
  // A support operator is refused with a code that says why (read-only access, a closed part).
  if (e.status === 403) return knownCodeText(e.detail) ?? t("errors.forbidden");
  if (e.status === 404) return t("errors.notFound");
  if (e.status === 400 || e.status === 409 || e.status === 422) return refusedInputText(e);
  if (e.status === 429) return t("errors.tooMany", { s: e.retryAfter || 60 });
  // A known code says more than "server error" (502 tg_unreachable, say).
  return knownCodeText(e.detail) ?? t("errors.server");
}

/** What a request that got no answer says, by why it got none (unansweredWhy). */
function unansweredText(why: string): string {
  return why === "timeout" ? t("errors.timeout") : why === "aborted" ? t("errors.aborted") : t("errors.network");
}

/** The text of the code an error came with, when the dictionary has one. */
export function knownCodeText(code: string): string | undefined {
  return code ? tMaybe(`errors.api.${code}`) : undefined;
}

/** What an error of the addons says, by its code's own words first: errorText takes any 503 for a node that is down. */
export const codeText = (e: unknown): string => (e instanceof ApiError ? knownCodeText(e.detail) : undefined) ?? errorText(e);

/** A request refused for what it holds: the first field's error, else what its code says. */
function refusedInputText(e: ApiError): string {
  return Object.values(e.fields)[0] || tMaybe(`errors.api.${e.detail}`) || t("errors.checkInput");
}
