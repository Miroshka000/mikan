import { CODE_PATTERN, CODES } from "./gen/contract.ts";
import type { Text } from "./status.ts";

const CODE = new RegExp(CODE_PATTERN);

/** Tells whether text is one an addon may give the admin as a code. */
export const isCode = (text: unknown): text is string => typeof text === "string" && CODE.test(text);

/** One entry of a refusal: the field at fault and the value the code speaks of, such as the scope of scope_denied. */
export interface ErrorDetail {
  readonly location?: string;
  readonly message?: string;
  readonly value?: unknown;
}

/** What a refusal has besides the status, a problem of RFC 9457. */
export interface RefusalDetails {
  readonly code?: string;
  readonly title?: string;
  readonly hint?: string;
  readonly errors?: readonly ErrorDetail[];
  readonly retryAfterMs?: number;
}

/** A refusal of the panel. Its message leaves out the values of errors, which may repeat what the call sent. */
export class ApiError extends Error {
  override readonly name = "ApiError";
  /** The operationId. */
  readonly op: string;
  readonly status: number;
  /** A code of the reference of errors, "" for a refusal without one. */
  readonly code: string;
  readonly title: string;
  readonly hint: string;
  readonly errors: readonly ErrorDetail[];
  /** How long the panel asks to wait, 0 when it does not say. */
  readonly retryAfterMs: number;
  /** Which attempt of the call was refused, from 1. */
  readonly attempt: number;

  constructor(op: string, status: number, details: RefusalDetails = {}, attempt = 1) {
    const { code = "", title = "", hint = "", errors = [], retryAfterMs = 0 } = details;
    super(`${op}: ${status}${code && ` ${code}`}${hint && `: ${hint}`}`);
    this.op = op;
    this.status = status;
    this.code = code;
    this.title = title;
    this.hint = hint;
    this.errors = errors;
    this.retryAfterMs = retryAfterMs;
    this.attempt = attempt;
  }

  /** The same call may be spared later, without a change by the author or the admin. */
  get temporary(): boolean {
    return passes(this.status, this.code);
  }
}

/**
 * What errors.yaml says of the code, and of a refusal without a known one its status. A 403 never
 * passes: budget_exhausted comes with it for a cap only the admin raises.
 */
export function passes(status: number, code: string): boolean {
  if (status === 403) return false;
  if (Object.hasOwn(CODES, code)) return CODES[code as keyof typeof CODES];
  return status === 408 || status === 425 || status === 429 || status >= 500;
}

/** The grant has no scope of the operation, or the panel has not turned it on. The call is not sent. */
export class ScopeError extends Error {
  override readonly name = "ScopeError";
}

/** The operation came with a later minor of the addon API than the panel speaks. The call is not sent. */
export class UnsupportedError extends Error {
  override readonly name = "UnsupportedError";
}

/**
 * The call names its key, its scope is granted with the selector event and an event is handled: the
 * panel opens the object of an event to the key without a name alone. The call is not sent.
 */
export class KeyError extends Error {
  override readonly name = "KeyError";
}

/**
 * A request without a whole answer: no connection, a cut one, a timeout. The panel may have acted
 * on it, unless it was unsent. It does not name the address of the panel.
 */
export class NoAnswerError extends Error {
  override readonly name = "NoAnswerError";
  readonly unsent: boolean;

  constructor(reason: string, unsent = false) {
    super(`no answer of the panel: ${reason}`);
    this.unsent = unsent;
  }
}

/** Why the addon cannot go on until the admin or the author acts. The message is the line for stderr. */
export class FatalError extends Error {
  override readonly name = "FatalError";
  readonly code: string;

  constructor(code: string, hint = "") {
    super(`${code}${hint && `: ${hint}`}`);
    this.code = code;
  }
}

export interface FailureOptions {
  /** The item may succeed later. An event with it comes again, and without it is passed over. */
  readonly retry?: boolean;
  /** For the journal alone. */
  readonly cause?: unknown;
}

/**
 * An error with the code of the answer to an item: a-z, 0-9, _ and ., up to 64 characters.
 *
 *     throw new Failure("provider_unavailable", { retry: true, cause: err });
 */
export class Failure extends Error {
  override readonly name = "Failure";
  readonly code: string;
  readonly retry: boolean;

  constructor(code: string, options: FailureOptions = {}) {
    super(code, options.cause === undefined ? undefined : { cause: options.cause });
    this.code = code;
    this.retry = options.retry ?? false;
  }
}

/**
 * An item its handler has not looked at, because of a trouble that is not the item's: an event waits
 * until it is over, however long, and no such delivery counts as a try. Any other item is answered as
 * after failure.
 */
export class Unseen extends Failure {
  /** What the admin reads while the events wait. */
  readonly told: Text;

  constructor(told: Text, failure: Failure) {
    super(failure.code, { retry: failure.retry, cause: failure.cause });
    this.told = told;
  }
}

/** The end of the signal that bounds the work, whoever noticed it. */
export const isAbort = (err: unknown): boolean => err instanceof DOMException && (err.name === "AbortError" || err.name === "TimeoutError");

const CAUSES_MAX = 4;

/** err for the journal: where an error of the author's code comes from, and of the SDK's own what it says. */
export function describe(err: unknown, depth = 0): string {
  if (!(err instanceof Error)) return String(err);
  const own = err instanceof ApiError || err instanceof ScopeError || err instanceof UnsupportedError || err instanceof KeyError || err instanceof NoAnswerError || err instanceof FatalError;
  const text = own || err instanceof Failure || isAbort(err) ? err.message : (err.stack ?? err.message);
  return err.cause === undefined || depth === CAUSES_MAX ? text : `${text}: ${describe(err.cause, depth + 1)}`;
}
