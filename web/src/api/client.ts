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
export function setCsrf(token: string) {
  csrfToken = token;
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
    // The API sends codes ("port_in_use") with an optional value; texts live in i18n.
    for (const e of b.errors ?? []) {
      const text = apiMessage(e.message ?? "", e.value);
      this.messages.push(text);
      if (!e.location) continue;
      const field = e.location.replace(/^body\./, "");
      this.fields[field] = text;
      this.codes[field] = e.message ?? "";
      this.values[field] = e.value;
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

const session: Middleware = {
  onRequest({ request }) {
    if (request.method !== "GET" && request.method !== "HEAD" && csrfToken) {
      request.headers.set("X-CSRF-Token", csrfToken);
    }
    return request;
  },
  onResponse({ response, request }) {
    if (response.status === 401 && !request.url.endsWith("/auth/login")) {
      window.dispatchEvent(new Event("mikan:unauthorized"));
    }
    return response;
  },
};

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

/** Human-readable message for errors the UI does not handle specially. */
export function errorText(e: unknown): string {
  if (!(e instanceof ApiError)) return t("errors.generic");
  if (e.status === 0) return e.detail === "timeout" ? t("errors.timeout") : e.detail === "aborted" ? t("errors.aborted") : t("errors.network");
  if (e.status === 503 && e.detail === "no_free_slots") return t("errors.noSlots");
  if (e.status === 503) return t("errors.nodeDown");
  // A support operator is refused with a code that says why (read-only access, a closed part).
  if (e.status === 403) return (e.detail ? tMaybe(`errors.api.${e.detail}`) : undefined) ?? t("errors.forbidden");
  if (e.status === 404) return t("errors.notFound");
  if (e.status === 400 || e.status === 409 || e.status === 422) return Object.values(e.fields)[0] || tMaybe(`errors.api.${e.detail}`) || t("errors.checkInput");
  if (e.status === 429) return t("errors.tooMany", { s: e.retryAfter || 60 });
  // A known code says more than "server error" (502 tg_unreachable, say).
  return (e.detail ? tMaybe(`errors.api.${e.detail}`) : undefined) ?? t("errors.server");
}
