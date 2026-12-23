// A request to the addon's own HTTP routes, which goes as a call of the method "http": the SDK and
// the relay of the addon make a request of it again.

/** The name of a call that is a request: the SDK and the relay keep it for that. */
export const HTTP_CALL = "http";

export type RequestOptions = {
  /** GET by default, POST with a body. */
  method?: "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** Any JSON value. */
  body?: unknown;
  /** How long to wait for the addon, from 300 to 15000; 10000 by default. */
  deadlineMs?: number;
};

/** The params of the call for a request to path, which begins with one slash and may have a query. */
export function requestParams(path: string, { method, body }: RequestOptions): Record<string, unknown> {
  return { method: method ?? (body === undefined ? "GET" : "POST"), path, body };
}
