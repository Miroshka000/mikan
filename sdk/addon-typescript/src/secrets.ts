import { operation, type Client, type Work } from "./client.ts";
import { NOWHERE, readUpTo, responseOf } from "./http.ts";
import { Secret } from "./secret.ts";
import type { Saved } from "./settings.ts";
import { now } from "./time.ts";

/** More than the panel takes for a request with all that is around it. */
const BODY_MAX = 1024 * 1024;
/** The longest the panel waits for a host. */
const FETCH_MAX_MS = 30_000;
/** What a fetch leaves of its time for the panel's answer to arrive. */
const WAY_BACK_MS = 500;

export interface SecretFetchInit extends RequestInit {
  /** The secrets of the manifest the panel puts into the request, each in the place its inject says. */
  readonly secrets?: readonly string[];
}

/** hmac-sha256, hmac-sha1, hmac-sha512 or another the panel knows. */
export type Algorithm = "hmac-sha256" | "hmac-sha1" | "hmac-sha512" | "equal" | (string & {});

/**
 * The secrets of the manifest by name. While a handler checks what the admin is about to save,
 * fetch and verify take the values he has just entered.
 */
export class Secrets {
  readonly #client: Client;
  readonly #work: Work;
  readonly #saved: () => Saved;

  constructor(client: Client, work: Work, saved: () => Saved) {
    this.#client = client;
    this.#work = work;
    this.#saved = saved;
  }

  /** Tells whether the admin has entered a secret. */
  isSet(name: string): boolean {
    return this.#saved().secrets.has(name);
  }

  /**
   * Has the panel send a request to a host of the manifest's egress with the secrets named.
   * Whatever the host answers is a response, a redirect too: the panel follows none. The values of
   * the secrets are cut out of it. It rejects with a refusal of the panel, such as egress_denied,
   * secret_unset with the secret's name in errors[0].message, or fetch_timeout.
   *
   * For a secret that is the whole address (inject: url) input is "" or the parameters alone,
   * "?wait=true". The headers of the answer have their bytes a character each, as those of any fetch.
   *
   * The panel waits for the host for as long as the handler has, 30 seconds at most. It never
   * repeats a request, and neither does fetch.
   */
  async fetch(input: string | URL | Request, { secrets, ...init }: SecretFetchInit = {}): Promise<Response> {
    // Request takes no address without a host, and the panel takes nothing else for such a secret.
    const inSecret = typeof input === "string" && /^(\?|$)/.test(input);
    const request = new Request(inSecret ? NOWHERE : input, init);
    const body = await readUpTo(request.body, BODY_MAX, AbortSignal.any([request.signal, this.#work.scope.signal]));
    if (body === undefined) throw new Error("the body of the request is over a mebibyte, the most the panel sends");
    const left = this.#work.scope.deadline - now() - WAY_BACK_MS;
    const asked = {
      method: request.method,
      url: inSecret ? input : request.url,
      headers: Object.fromEntries([...request.headers].map(([name, value]) => [canonical(name), value])),
      ...(body.byteLength > 0 ? inJson(body) : {}),
      secrets,
      timeout_ms: Math.max(Math.floor(Math.min(left, FETCH_MAX_MS)), 1),
    };
    return answerOf((await this.#client.json(this.#work, { op: operation("fetch-addon-net"), body: asked, signal: request.signal })) as unknown as Fetched);
  }

  /**
   * Checks the signature mac of data by a secret, without its value: a partner's webhook, for one.
   * mac is in hex or base64. The algorithm equal compares data with the secret itself, and mac is
   * left out then. After ten signatures that did not fit in an hour the panel refuses with
   * rate_limited.
   */
  async verify(name: string, alg: Algorithm, data: string | Uint8Array, mac = ""): Promise<boolean> {
    // The base64 of a digest ends with =, as no digest is of a multiple of three bytes.
    const mac_encoding = /^[0-9a-f]*$/i.test(mac) ? undefined : "base64";
    const body = { data_base64: base64(data), alg, mac: mac || undefined, mac_encoding };
    const { valid } = await this.#client.json(this.#work, { op: operation("verify-addon-secret"), path: [name], body });
    return valid === true;
  }

  /** Signs data by a secret with delivery: value and gives the signature in hex. */
  async sign(name: string, alg: Algorithm, data: string | Uint8Array): Promise<string> {
    const { mac } = await this.#client.json(this.#work, { op: operation("hmac-addon-secret"), path: [name], body: { data_base64: base64(data), alg } });
    return String(mac);
  }

  /**
   * Reads a secret with delivery: value, for a protocol the panel cannot put it into. The panel
   * writes into its journal that the addon has read it.
   */
  async value(name: string): Promise<Secret> {
    const { value } = await this.#client.json(this.#work, { op: operation("get-addon-secret"), path: [name] });
    if (typeof value !== "string") throw new Error("the panel's answer has no value of the secret");
    return new Secret(value);
  }
}

const base64 = (data: string | Uint8Array): string => Buffer.from(data as Uint8Array).toString("base64");

/** content-type as Content-Type: HTTP takes both, and the panel's rules for headers are written so. */
const canonical = (name: string): string => name.replace(/(^|-)[a-z]/g, (start) => start.toUpperCase());

/** A body as text when it is one, or else in base64. */
function inJson(body: Uint8Array): { body: string } | { body_base64: string } {
  try {
    return { body: new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(body) };
  } catch {
    return { body_base64: base64(body) };
  }
}

interface Fetched {
  readonly status: number;
  readonly headers?: Readonly<Record<string, readonly string[]>>;
  readonly body?: string;
  readonly body_base64?: string;
}

/** The host has done what it was asked, so nothing it answers with is an error here: the author would ask again. */
function answerOf({ status, headers: given, body, body_base64 }: Fetched): Response {
  const headers = new Headers();
  for (const [name, values] of Object.entries(given ?? {})) {
    for (const value of values) {
      try {
        headers.append(name, Buffer.from(value).toString("latin1"));
      } catch {
        // A name or a value HTTP does not allow: Headers has no place for it.
      }
    }
  }
  return responseOf(status, headers, body_base64 === undefined ? (body ?? "") : Buffer.from(body_base64, "base64"));
}
