import { Agent } from "undici";
import { ApiError, isCode, NoAnswerError, type ErrorDetail } from "./error.ts";
import type { Secret } from "./secret.ts";
import { Scope } from "./time.ts";

/** Request takes whole addresses alone; nobody goes to this one. */
export const NOWHERE = "http://addon.invalid";

/** The statuses whose answers have no body, which Response would refuse one with. */
const BODILESS = new Set([204, 205, 304]);
/** The statuses Response takes. A host may answer with any of three digits. */
const STATUS_MIN = 200;
const STATUS_MAX = 599;

/** A request on the wire; path is escaped and carries the query. */
export interface WireRequest {
  readonly method: string;
  readonly path: string;
  readonly headers: Readonly<Record<string, string>>;
  readonly body: Uint8Array | undefined;
  readonly signal: AbortSignal;
}

/** An answer, read whole. */
export interface WireAnswer {
  readonly status: number;
  readonly headers: Headers;
  readonly body: Uint8Array;
}

/** The way to the panel. The tests have one without a socket. */
export type Network = (request: WireRequest) => Promise<WireAnswer>;

export type Scheme = "Bootstrap" | "Bearer";

export interface WireCall {
  /** The operationId. */
  readonly op: string;
  readonly method: string;
  readonly path: string;
  readonly headers?: Readonly<Record<string, string>>;
  readonly body?: Uint8Array;
  readonly contentType?: string;
  /** Bounds one attempt, a minute without it. */
  readonly timeoutMs?: number;
}

/** A page of the store alone carries a mebibyte of values, and a cut one would be no JSON. */
const ANSWER_MAX = 16 * 1024 * 1024;
/** net/fetch answers in up to 30 seconds. */
const ATTEMPT_TIMEOUT_MS = 60_000;
const DIAL_TIMEOUT_MS = 5000;
/** Bounds what a Retry-After may ask. */
const RETRY_AFTER_MAX_S = 7 * 24 * 3600;

/** What the system says of a request that never reached the panel. */
const UNSENT = new Set(["ECONNREFUSED", "ENOTFOUND", "EAI_AGAIN", "EHOSTUNREACH", "ENETUNREACH", "UND_ERR_CONNECT_TIMEOUT"]);

class AnswerTooLargeError extends Error {
  constructor() {
    super(`the panel's answer is over ${ANSWER_MAX / 1024 / 1024} MiB`);
  }
}

/**
 * The network to the addon listener at address, host:port or a URL as MIKAN_API gives it. It never
 * goes through a proxy: that of the container is for the hosts of egress and refuses the panel. It
 * follows no redirects: whoever sends one would get the token.
 */
export function panelNetwork(address: string): Network {
  const text = address.trim();
  const withScheme = text.includes("://") ? text : `http://${text}`;
  if (!URL.canParse(withScheme) || !/^https?:$/.test(new URL(withScheme).protocol)) {
    throw new Error("the address of the panel (MIKAN_API) is not host:port nor an http URL");
  }
  const { origin, pathname } = new URL(withScheme);
  const base = pathname.replace(/\/+$/, "");
  const agent = new Agent({ connect: { timeout: DIAL_TIMEOUT_MS }, headersTimeout: 0, bodyTimeout: 0 });
  return async ({ method, path, headers, body, signal }) => {
    const answer = await agent.request({ origin, path: base + path, method, headers: { ...headers }, body: body ?? null, signal });
    const read = await readUpTo(answer.body, ANSWER_MAX);
    if (read === undefined) throw new AnswerTooLargeError();
    const given = new Headers();
    for (const [name, value] of Object.entries(answer.headers)) {
      for (const one of Array.isArray(value) ? value : [value ?? ""]) given.append(name, one);
    }
    return { status: answer.statusCode, headers: given, body: read };
  };
}

/** The response of a server that has answered, whatever its status. */
export function responseOf(status: number, headers: Headers, body: ConstructorParameters<typeof Response>[0]): Response {
  const isUsual = status >= STATUS_MIN && status <= STATUS_MAX;
  const response = new Response(BODILESS.has(status) ? null : body, { status: isUsual ? status : STATUS_MAX, headers });
  return isUsual ? response : Object.defineProperty(response, "status", { value: status });
}

/**
 * All of a body, or undefined for one over max bytes, of which it reads no more. It rejects once
 * signal is aborted, also while a body that has stalled gives nothing.
 */
export async function readUpTo(body: AsyncIterable<Uint8Array> | null, max: number, signal?: AbortSignal): Promise<Uint8Array | undefined> {
  signal?.throwIfAborted();
  if (body === null) return new Uint8Array();
  const chunks = body[Symbol.asyncIterator]();
  let leave = (): void => undefined;
  const gone = new Promise<never>((_, reject) => (leave = () => reject(signal?.reason)));
  signal?.addEventListener("abort", leave, { once: true });
  const read: Uint8Array[] = [];
  let size = 0;
  try {
    for (;;) {
      const { done, value } = await Promise.race([chunks.next(), gone]);
      if (done === true) return Buffer.concat(read);
      size += value.byteLength;
      if (size > max) return undefined;
      read.push(value);
    }
  } finally {
    signal?.removeEventListener("abort", leave);
    void chunks.return?.().catch(() => undefined); // it may wait for the chunk that never comes
  }
}

/** One attempt of call with a credential. It rejects with an ApiError, a NoAnswerError or the reason scope ended with. */
export async function send(network: Network, scope: Scope, call: WireCall, scheme: Scheme, credential: Secret, attempt = 1): Promise<WireAnswer> {
  const headers: Record<string, string> = { ...call.headers, authorization: `${scheme} ${credential.reveal()}`, accept: "application/json" };
  if (call.contentType !== undefined) headers["content-type"] = call.contentType;
  const patience = new Scope([scope], call.timeoutMs ?? ATTEMPT_TIMEOUT_MS);
  let answer: WireAnswer;
  try {
    answer = await network({ method: call.method, path: call.path, headers, body: call.body, signal: patience.signal });
  } catch (err) {
    scope.signal.throwIfAborted();
    if (err instanceof AnswerTooLargeError) throw err;
    throw patience.aborted ? new NoAnswerError("timeout") : broken(err);
  } finally {
    patience.release();
  }
  if (answer.status < 200 || answer.status > 299) throw refusalOf(call.op, answer, attempt);
  return answer;
}

/** What an error of the network means, without the address in it. */
function broken(err: unknown): NoAnswerError {
  const code = codeOf(err) ?? codeOf((err as { cause?: unknown } | undefined)?.cause);
  return new NoAnswerError(code ?? "the connection broke", code !== undefined && UNSENT.has(code));
}

function codeOf(err: unknown): string | undefined {
  const code = (err as { code?: unknown } | null | undefined)?.code;
  return typeof code === "string" ? code : undefined;
}

/**
 * Reads a refusal, whether or not its body is a problem: something between the addon and the panel
 * may have answered. The detail is a code or a sentence.
 */
function refusalOf(op: string, answer: WireAnswer, attempt: number): ApiError {
  const seconds = /^\d+$/.test(answer.headers.get("retry-after") ?? "") ? Number(answer.headers.get("retry-after")) : 0;
  const retryAfterMs = Math.min(seconds, RETRY_AFTER_MAX_S) * 1000;
  const doc = parseObject(answer.body);
  const text = (value: unknown): string => (typeof value === "string" ? value : "");
  const errors = Array.isArray(doc["errors"]) ? doc["errors"].filter((e): e is ErrorDetail => typeof e === "object" && e !== null) : [];
  const code = isCode(doc["detail"]) ? doc["detail"] : "";
  return new ApiError(op, answer.status, { code, title: text(doc["title"]), hint: text(doc["hint"]), errors, retryAfterMs }, attempt);
}

/** The object in body, or an empty one for anything else. */
export function parseObject(body: Uint8Array): Record<string, unknown> {
  try {
    const value: unknown = JSON.parse(new TextDecoder().decode(body));
    return typeof value === "object" && value !== null ? (value as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}
