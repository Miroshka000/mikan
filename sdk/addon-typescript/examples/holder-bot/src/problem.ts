import type { HttpResponse } from "./http.ts";

// the addons-v3/reference/errors docs: /api/v1 answers errors in RFC 9457 with a machine code in `detail`
// and a `hint` for people (problemFrom). The Bot API proxy answers in the Bot API shape: error_code is
// the HTTP status, description is "<code>: <hint>", a 429 carries parameters.retry_after (botProblemFrom).

const MAX_RETRY_AFTER_MS = 30_000;

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly hint: string;
  // errors[0].value: for scope_denied it names the missing scope.
  readonly value: string;
  readonly retryAfterMs: number;

  constructor(status: number, code: string, hint: string, value: string, retryAfterMs: number) {
    super(`${status} ${code}${value ? ` (${value})` : ""}`);
    this.status = status;
    this.code = code;
    this.hint = hint;
    this.value = value;
    this.retryAfterMs = retryAfterMs;
  }

  // Worth the same request again after a pause; budget_exhausted is not: its Retry-After
  // points to the next budget window, often hours away.
  get retryable(): boolean {
    if (this.code === "budget_exhausted") return false;
    return this.status === 429 || this.status === 503 || this.code === "idempotency_in_progress";
  }
}

// Handshake answers that no retry fixes: the admin has to act, so the process stops with
// the reason the admin sees on the add-on card (the addons-v3/runtime docs).
export const FATAL_CODES = new Set([
  "bootstrap_invalid",
  "not_approved",
  "grant_suspended",
  "suspended",
  "grant_digest",
  "epoch_stale",
  "api_unsupported",
  "wrong_listener",
]);

interface ProblemBody {
  detail?: string;
  hint?: string;
  errors?: { value?: unknown }[];
}

interface BotErrorBody {
  error_code?: number;
  description?: string;
  parameters?: { retry_after?: number };
}

// The panel's code at the start of a proxy refusal, such as "chat_denied: …". Telegram's own
// errors start with a capital ("Forbidden: bot was blocked by the user") and get telegram_<status>.
const PANEL_CODE = /^([a-z][a-z0-9_]*):\s*/;

export function problemFrom(res: HttpResponse): ApiError {
  const body = (res.json ?? {}) as ProblemBody;
  const value = body.errors?.[0]?.value;
  return new ApiError(
    res.status,
    body.detail ?? `http_${res.status}`,
    body.hint ?? "",
    typeof value === "string" ? value : "",
    retryAfterMs(res.header("Retry-After")),
  );
}

export function botProblemFrom(res: HttpResponse): ApiError {
  const body = (res.json ?? {}) as BotErrorBody;
  const status = body.error_code ?? res.status;
  const description = body.description ?? "";
  const match = PANEL_CODE.exec(description);
  const code = match ? match[1] : `telegram_${status}`;
  const hint = match ? description.slice(match[0].length) : description;
  return new ApiError(status, code, hint, "", retryAfterMs(body.parameters?.retry_after));
}

function retryAfterMs(seconds: string | number | null | undefined): number {
  const n = Number(seconds ?? 1);
  const ms = Number.isFinite(n) && n > 0 ? n * 1000 : 1000;
  return Math.min(ms, MAX_RETRY_AFTER_MS);
}

export function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal?.addEventListener("abort", () => {
      clearTimeout(timer);
      resolve();
    }, { once: true });
  });
}
