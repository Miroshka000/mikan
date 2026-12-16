import type { Transport } from "./http.ts";
import type { GrantScope, Handshake } from "./types.ts";
import { FATAL_CODES, problemFrom } from "./problem.ts";
import { logError, logInfo, logWarn } from "./log.ts";

// the addons-v3/runtime docs–5.2: the bootstrap file (mab_) is exchanged for a 15-minute access token (mat_).
// The token lives only in memory and is renewed at 2/3 of its life, so a request never
// carries one that is about to expire. The handshake also returns the grant (the addons-v3/runtime docs):
// optional scopes the admin declined are simply absent, and the bot works without them.

const ADDON_API_VERSIONS = ["3.0"];
const SDK_NAME = "example-ts/0.1.0";
const HANDSHAKE_TIMEOUT_MS = 10_000;
const RENEW_AT_FRACTION = 2 / 3;
const RENEW_RETRY_MS = 5_000;

export interface SessionOptions {
  apiBase: string;
  ref: string;
  version: string;
  readBootstrap: () => string;
  transport: Transport;
  // Called when the panel refuses the installation for good; the process must stop.
  onFatal: (reason: string) => void;
}

export class Session {
  readonly #opts: SessionOptions;
  #token = "";
  #scopes: GrantScope[] = [];
  #timer: ReturnType<typeof setTimeout> | undefined;
  #inFlight: Promise<void> | undefined;
  #stopped = false;

  constructor(opts: SessionOptions) {
    this.#opts = opts;
  }

  token(): string {
    return this.#token;
  }

  // Answers from the grant without a request, as ctx.can() in the SDKs (the addons-v3/runtime docs).
  can(scope: string): boolean {
    return this.#scopes.some((s) => s.scope === scope);
  }

  // Concurrent callers (a 401 on two loops at once) share one handshake.
  renew(): Promise<void> {
    this.#inFlight ??= this.#handshake().finally(() => {
      this.#inFlight = undefined;
    });
    return this.#inFlight;
  }

  stop(): void {
    this.#stopped = true;
    clearTimeout(this.#timer);
  }

  async #handshake(): Promise<void> {
    const res = await this.#opts.transport({
      method: "POST",
      url: `${this.#opts.apiBase}/api/v1/addon/session`,
      headers: { Authorization: `Bootstrap ${this.#opts.readBootstrap()}` },
      body: { sdk: SDK_NAME, addon_api: ADDON_API_VERSIONS, ref: this.#opts.ref, version: this.#opts.version, features: [] },
      timeoutMs: HANDSHAKE_TIMEOUT_MS,
    });
    if (res.status !== 200) throw problemFrom(res);
    const hs = res.json as Handshake;
    this.#token = hs.token;
    this.#scopes = hs.grant.scopes;
    logInfo("session", { iid: hs.addon.iid, epoch: hs.addon.epoch, addon_api: hs.addon_api, grant_rev: hs.grant.rev });
    this.#schedule(hs.expires_in * 1000 * RENEW_AT_FRACTION);
  }

  #schedule(ms: number): void {
    clearTimeout(this.#timer);
    if (this.#stopped) return;
    this.#timer = setTimeout(() => void this.#renewInBackground(), ms);
  }

  async #renewInBackground(): Promise<void> {
    try {
      await this.renew();
    } catch (err) {
      const code = (err as { code?: string }).code ?? String(err);
      if (FATAL_CODES.has(code)) {
        logError("session refused", { code });
        this.#opts.onFatal(code);
        return;
      }
      // The old token still has a third of its life: retry well before it runs out.
      logWarn("session renew failed, retrying", { code });
      this.#schedule(RENEW_RETRY_MS);
    }
  }
}
