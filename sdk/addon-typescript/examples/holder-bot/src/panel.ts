import type { HttpMethod, Transport } from "./http.ts";
import type { Session } from "./session.ts";
import { ApiError, problemFrom, sleep } from "./problem.ts";
import { logWarn } from "./log.ts";

// Calls to the panel's /api/v1 on the add-on listener with the mat_ token.
// Retries follow the addons-v3/reference/errors docs: Retry-After on 429 and 503, a fresh token once on token_expired.
// A retry sends the same Idempotency-Key, so the panel answers a repeat with the stored
// response instead of doing the action twice (the addons-v3/runtime docs).

const DEFAULT_TIMEOUT_MS = 10_000;
const MAX_ATTEMPTS = 3;

export interface PanelRequest {
  method: HttpMethod;
  path: string;
  body?: unknown;
  // the addons-v3/runtime docs: every /api/v1/accounts/{account}/** call needs the interaction of that account.
  interaction?: string;
  // Required for mutating API operations; the inbox protocol's own calls go without it.
  idempotencyKey?: string;
  timeoutMs?: number;
  signal?: AbortSignal;
}

export class PanelClient {
  readonly #apiBase: string;
  readonly #session: Session;
  readonly #transport: Transport;

  constructor(apiBase: string, session: Session, transport: Transport) {
    this.#apiBase = apiBase;
    this.#session = session;
    this.#transport = transport;
  }

  async call<T>(req: PanelRequest): Promise<T> {
    let renewed = false;
    for (let attempt = 1; ; attempt++) {
      try {
        return await this.#once<T>(req);
      } catch (err) {
        if (!(err instanceof ApiError)) throw err;
        if (err.code === "token_expired" && !renewed) {
          renewed = true;
          await this.#session.renew();
          continue;
        }
        if (!err.retryable || attempt >= MAX_ATTEMPTS) throw err;
        logWarn("panel retry", { path: req.path, code: err.code, wait_ms: err.retryAfterMs });
        await sleep(err.retryAfterMs, req.signal);
      }
    }
  }

  async #once<T>(req: PanelRequest): Promise<T> {
    const res = await this.#transport({
      method: req.method,
      url: this.#apiBase + req.path,
      headers: this.#headers(req),
      body: req.body,
      timeoutMs: req.timeoutMs ?? DEFAULT_TIMEOUT_MS,
      signal: req.signal,
    });
    if (res.status >= 200 && res.status < 300) return res.json as T;
    throw problemFrom(res);
  }

  #headers(req: PanelRequest): Record<string, string> {
    const headers: Record<string, string> = { Authorization: `Bearer ${this.#session.token()}` };
    if (req.interaction) headers["Mikan-Interaction"] = req.interaction;
    if (req.idempotencyKey) headers["Idempotency-Key"] = req.idempotencyKey;
    return headers;
  }
}
