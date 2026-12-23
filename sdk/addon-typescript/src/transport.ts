import { ApiError, NoAnswerError } from "./error.ts";
import { NET_FETCH_CONCURRENT } from "./gen/contract.ts";
import { send, type Network, type WireAnswer, type WireCall } from "./http.ts";
import { Limiter, type Limits } from "./limiter.ts";
import type { Secret } from "./secret.ts";
import { Backoff, now, Pulse, type Scope, sleep } from "./time.ts";

/** net/fetch, of which the panel takes NET_FETCH_CONCURRENT at once. */
const FETCH_OPERATION = "fetch-addon-net";
const PAYMENT_UNAVAILABLE = "payment_unavailable";
/** One attempt may try the token it had, the one that came meanwhile, and the one it asked for itself. */
const TOKENS_PER_ATTEMPT = 3;
/** The longest a call waits before a repeat: past it the caller decides. */
const RETRY_WAIT_MAX_MS = 10_000;
const DEFAULT_ATTEMPTS = 5;

export interface PanelCall extends WireCall {
  /** protocol: of the protocol itself, before the author's calls; read: it changes nothing. */
  readonly rate?: string | undefined;
  /** The call may go again after a break or a 5xx. */
  readonly repeat: boolean;
  /** How many times it goes at most, 5 without it; Infinity: until its scope ends. */
  readonly attempts?: number;
}

/** What a call needs of the session with the panel. */
export interface Credentials {
  /** The token in force, once there is one. */
  token(scope: Scope): Promise<Secret>;
  /** Has another token than used in force, or tells why there is none. */
  renew(scope: Scope, used: Secret): Promise<void>;
  /** Tells the session of a refusal that ends it, such as a suspended grant. */
  refused(refusal: ApiError): void;
  readonly limits: Limits;
}

/** Sends the calls of an addon with the token in force, at the rate of the session. */
export class Transport {
  readonly #network: Network;
  readonly #session: Credentials;
  readonly #limiter = new Limiter();
  #fetches = 0;
  readonly #fetched = new Pulse();

  constructor(network: Network, session: Credentials) {
    this.#network = network;
    this.#session = session;
  }

  /** Sends call and repeats it as it allows. */
  async do(scope: Scope, call: PanelCall): Promise<WireAnswer> {
    if (call.op !== FETCH_OPERATION) return this.#repeated(scope, call);
    while (this.#fetches >= NET_FETCH_CONCURRENT) await this.#fetched.wait(scope.signal);
    this.#fetches++;
    try {
      return await this.#repeated(scope, call);
    } finally {
      this.#fetches--;
      this.#fetched.fire();
    }
  }

  async #repeated(scope: Scope, call: PanelCall): Promise<WireAnswer> {
    const pauses = new Backoff(RETRY_WAIT_MAX_MS);
    for (let attempt = 1; ; attempt++) {
      try {
        return await this.#attempt(scope, call, attempt);
      } catch (err) {
        const pause = pauseBefore(scope, call, err, attempt, pauses);
        if (pause === undefined) throw err;
        await sleep(pause, scope.signal).catch(() => {
          throw err;
        });
      }
    }
  }

  /**
   * One attempt with a token the panel takes: a refused token means that the call was not looked
   * at, so whatever it is, it goes again with the next one.
   */
  async #attempt(scope: Scope, call: PanelCall, attempt: number): Promise<WireAnswer> {
    for (let tried = 1; ; tried++) {
      const token = await this.#session.token(scope);
      await this.#limiter.wait(scope.signal, this.#session.limits, call.rate === "protocol", mutates(call));
      try {
        return await send(this.#network, scope, call, "Bearer", token, attempt);
      } catch (err) {
        if (!(err instanceof ApiError)) throw err;
        if (!isStaleToken(err)) {
          this.#session.refused(err);
          throw err;
        }
        await this.#session.renew(scope, token);
        if (tried === TOKENS_PER_ATTEMPT) throw err;
      }
    }
  }
}

const mutates = (call: PanelCall): boolean => !call.rate && call.method !== "GET" && call.method !== "HEAD";

/** The refusals of the token rather than of the call. */
function isStaleToken(refusal: ApiError): boolean {
  return ["unauthorized", "token_expired", "epoch_stale"].includes(refusal.code) || (refusal.status === 401 && refusal.code === "");
}

/** How long to wait before call goes again after err; undefined: it does not go again. */
function pauseBefore(scope: Scope, call: PanelCall, err: unknown, attempt: number, pauses: Backoff): number | undefined {
  if (scope.aborted || attempt >= (call.attempts ?? DEFAULT_ATTEMPTS) || !mayRepeat(call, err)) return undefined;
  const pause = Math.max(pauses.next(), err instanceof ApiError ? err.retryAfterMs : 0);
  return pause > RETRY_WAIT_MAX_MS || now() + pause > scope.deadline ? undefined : pause;
}

/**
 * What the panel refused by its rate it has not done, so that goes for every call; after a break or
 * a 5xx it may have acted, and only a call harmless to repeat goes again. A payment provider that did
 * not answer the panel is not asked again at once: each time would be one more payment of the panel and
 * one more invoice of the provider.
 */
function mayRepeat(call: PanelCall, err: unknown): boolean {
  if (err instanceof ApiError && err.code === PAYMENT_UNAVAILABLE) return false;
  if (err instanceof ApiError) return err.status === 429 || (call.repeat && err.temporary);
  return call.repeat && err instanceof NoAnswerError;
}
