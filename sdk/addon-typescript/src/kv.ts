import type { Client, ClientCall, Work } from "./client.ts";
import { operation } from "./client.ts";
import { ApiError } from "./error.ts";
import { rawElements, rawFields } from "./raw-json.ts";

/** How many keys one page of all asks for. */
const PAGE_KEYS = 1000;

/** The key has another value than the write expects: ifAbsent found one, or ifVersion another version. */
export class ConflictError extends Error {
  override readonly name = "ConflictError";

  constructor(key: string) {
    super(`the key ${key} has another value than the write expects`);
  }
}

/** A value with its version, which grows with each write of the key. */
export class Entry {
  readonly key: string;
  readonly value: Uint8Array;
  readonly version: number;
  /** When the value goes, RFC 3339. Only all gives it, and not for a value that stays. */
  readonly expiresAt: string | undefined;

  constructor(key: string, value: Uint8Array, version: number, expiresAt?: string) {
    this.key = key;
    this.value = value;
    this.version = version;
    this.expiresAt = expiresAt;
  }

  text(): string {
    return new TextDecoder().decode(this.value);
  }

  json<T = unknown>(): T {
    return JSON.parse(this.text()) as T;
  }
}

export interface Lifetime {
  /** Seconds until the value goes, rounded up; up to 366 days. Without it the value stays until it is deleted. */
  readonly ttl?: number;
}

export interface WriteConditions extends Lifetime {
  /** Write only when the key has no value. */
  readonly ifAbsent?: boolean;
  /** Write only over the version get gave. */
  readonly ifVersion?: number;
}

/** An operation of a batch. A value there is any JSON; other bytes go by put alone. */
export type BatchOp =
  | { readonly op: "get"; readonly key: string }
  | ({ readonly op: "put"; readonly key: string; readonly value: unknown } & WriteConditions)
  | { readonly op: "delete"; readonly key: string; readonly ifVersion?: number };

/** What one operation of a batch came to. */
export interface BatchResult {
  readonly key: string;
  /** The value of a get, absent for a key without one. */
  readonly entry?: Entry;
  /** Why the operation was not done, such as a ConflictError. */
  readonly error?: Error;
}

/** The store of the installation. */
export class Store {
  readonly #client: Client;
  readonly #work: Work;

  constructor(client: Client, work: Work) {
    this.#client = client;
    this.#work = work;
  }

  /** Reads the value of key byte for byte; undefined without one. */
  async get(key: string): Promise<Entry | undefined> {
    try {
      const { headers, body } = await this.#client.do(this.#work, { op: operation("get-addon-kv"), path: [key] });
      const version = /^"?(\d+)"?$/.exec(headers.get("etag") ?? "")?.[1];
      if (version === undefined) throw new Error("the panel's answer has no version of the value");
      return new Entry(key, body, Number(version));
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return undefined;
      throw err;
    }
  }

  /** Writes the value of key as it is; a ConflictError when a condition is not met. */
  async put(key: string, value: string | Uint8Array, options: WriteConditions = {}): Promise<void> {
    const { ttl, if_absent, if_match } = conditionsOf(options);
    const body = typeof value === "string" ? new TextEncoder().encode(value) : value;
    await this.#change(key, { op: operation("put-addon-kv"), path: [key], query: { ttl, if_absent: if_absent && 1 }, headers: matching(if_match), body });
  }

  /** Removes key; a key without a value is no error. */
  async delete(key: string, options: Pick<WriteConditions, "ifVersion"> = {}): Promise<void> {
    await this.#change(key, { op: operation("delete-addon-kv"), path: [key], headers: matching(options.ifVersion) });
  }

  /**
   * Adds by, which may be negative, to the whole number under key and gives the sum; a key without
   * a value counts from 0. Without a ttl the time of the value stays as it was. After a break
   * nobody knows whether the panel has counted, so it is not repeated.
   */
  async incr(key: string, by = 1, options: Lifetime = {}): Promise<number> {
    const { value } = await this.#client.json(this.#work, { op: operation("incr-addon-kv"), body: { key, by, ttl: secondsOf(options.ttl) } });
    return value as number;
  }

  /**
   * Goes over the keys that start with prefix, in their order, a page at a time. A value that is
   * JSON comes without the spaces between its parts; get gives the bytes as they were written.
   */
  async *all(prefix = ""): AsyncGenerator<Entry, void, undefined> {
    let cursor: string | undefined;
    do {
      const text = await this.#client.jsonText(this.#work, { op: operation("list-addon-kv"), query: { prefix, limit: PAGE_KEYS, cursor } });
      for (const item of itemsOf<WirePageItem>(text, "items")) yield new Entry(item.key, bytesOf(item), item.version, item.expires_at ?? undefined);
      cursor = (JSON.parse(text) as { next_cursor?: string | null }).next_cursor || undefined;
    } while (cursor !== undefined);
  }

  /**
   * Does up to 100 operations in their order with one request, each on its own: one refused undoes
   * no other. It rejects when the batch as a whole failed, of which nothing may be known then, and
   * is not repeated after a break.
   *
   * An answer carries about a mebibyte of values. What does not fit is read by get, but for a key
   * that a later operation of the batch writes: its result is the refusal kv_answer_full.
   */
  async batch(ops: readonly BatchOp[]): Promise<BatchResult[]> {
    if (ops.length === 0) return [];
    const results = itemsOf<WireResult>(await this.#client.jsonText(this.#work, { op: operation("batch-addon-kv"), body: { ops: ops.map(wireOf) } }), "results");
    if (results.length !== ops.length) throw new Error("the panel answered another number of operations than it got");
    const out: BatchResult[] = [];
    for (const [i, result] of results.entries()) {
      const op = ops[i]!;
      if (result.code === "kv_answer_full" && !ops.slice(i + 1).some((later) => later.op !== "get" && later.key === op.key)) {
        out.push(await this.#readAlone(op.key));
      } else {
        out.push(resultOf(op, result));
      }
    }
    return out;
  }

  async #readAlone(key: string): Promise<BatchResult> {
    try {
      const entry = await this.get(key);
      return entry === undefined ? { key } : { key, entry };
    } catch (err) {
      return { key, error: err as Error };
    }
  }

  async #change(key: string, call: ClientCall): Promise<void> {
    try {
      await this.#client.do(this.#work, call);
    } catch (err) {
      throw err instanceof ApiError ? reasonOf(key, err) : err;
    }
  }
}

/** A conflict is no refusal of the panel: an event whose handler met one is worth another try. */
const reasonOf = (key: string, refusal: ApiError): Error => (refusal.code === "kv_version_mismatch" ? new ConflictError(key) : refusal);

/** A value in a JSON answer: its own text when it is JSON itself, or else in base64. */
interface WireValue {
  readonly value?: string;
  readonly value_base64?: string;
}

interface WirePageItem extends WireValue {
  readonly key: string;
  readonly version: number;
  readonly expires_at?: string | null;
}

interface WireResult extends WireValue {
  readonly status: number;
  readonly version?: number;
  readonly code?: string;
}

const bytesOf = ({ value, value_base64 }: WireValue): Uint8Array =>
  value === undefined ? Buffer.from(value_base64 ?? "", "base64") : new TextEncoder().encode(value);

/** The objects of the list field in the JSON text of an answer, the value of each as it is written there. */
function itemsOf<T extends WireValue>(text: string, field: string): T[] {
  return rawElements(rawFields(text).get(field) ?? "[]").map((item) => ({ ...(JSON.parse(item) as T), value: rawFields(item).get("value") }));
}

function resultOf(op: BatchOp, result: WireResult): BatchResult {
  const { key } = op;
  if (result.status >= 200 && result.status < 300) return op.op === "get" ? { key, entry: new Entry(key, bytesOf(result), result.version ?? 0) } : { key };
  if (op.op === "get" && result.status === 404) return { key };
  return { key, error: reasonOf(key, new ApiError("batch-addon-kv", result.status, { code: result.code ?? "" })) };
}

function wireOf(op: BatchOp): object {
  if (op.op === "get") return op;
  if (op.op === "delete") return { op: op.op, key: op.key, if_match: op.ifVersion };
  if (op.value === undefined) throw new TypeError(`the value of ${op.key} is no JSON`);
  return { op: op.op, key: op.key, value: op.value, ...conditionsOf(op) };
}

function conditionsOf({ ttl, ifAbsent, ifVersion }: WriteConditions): { ttl: number | undefined; if_absent: true | undefined; if_match: number | undefined } {
  if (ifAbsent && ifVersion !== undefined) throw new Error("ifAbsent and ifVersion exclude each other");
  return { ttl: secondsOf(ttl), if_absent: ifAbsent || undefined, if_match: ifVersion };
}

function secondsOf(ttl: number | undefined): number | undefined {
  if (ttl !== undefined && !(ttl > 0)) throw new Error("a value lives for a second at least");
  return ttl === undefined ? undefined : Math.ceil(ttl);
}

const matching = (version: number | undefined): Record<string, string> => (version === undefined ? {} : { "if-match": String(version) });
