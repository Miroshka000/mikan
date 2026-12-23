import { createHash } from "node:crypto";
import { readFile, stat } from "node:fs/promises";
import { join } from "node:path";
import { ApiError } from "./error.ts";
import type { Logger } from "./log.ts";
import type { Session } from "./session.ts";
import type { Status } from "./status.ts";
import { Backoff, sleep, type Scope } from "./time.ts";
import type { PanelCall, Transport } from "./transport.ts";

/** The archive with the pages, as mikan-addon pack writes it. */
export const ARCHIVE = "ui.tar.gz";
/** What the panel takes for the archive. */
const ARCHIVE_MAX = 16 * 1024 * 1024;
const UPLOAD_TIMEOUT_MS = 5 * 60_000;
/** Bounds the pause after a failed upload; the panel's own pauses are up to this. */
const UPLOAD_PAUSE_MAX_MS = 10 * 60_000;

const STATUS = "ui_bundle";
const MESSAGE = {
  ru: "Страницы аддона не открываются: панель не приняла их файлы. Причина — в журнале аддона",
  en: "The addon's pages do not open: the panel did not take their files. The reason is in its journal",
};

/** The archive with the pages of an addon. sha256 is its name for the panel, as contributes.ui.bundle has it. */
export interface Bundle {
  readonly sha256: string;
  readonly data: Uint8Array;
}

/**
 * Reads the archive the manifest names from the first of dirs that has it. One the manifest does
 * not name is refused here: the panel would refuse it after each start.
 */
export async function readBundle(dirs: readonly string[], named: string): Promise<Bundle> {
  for (const dir of dirs) {
    const file = join(dir, ARCHIVE);
    const found = await stat(file).catch((err: NodeJS.ErrnoException) => {
      if (err.code !== "ENOENT") throw err;
      return undefined;
    });
    if (found === undefined) continue;
    if (found.size > ARCHIVE_MAX) throw new Error(`${ARCHIVE} is over ${ARCHIVE_MAX} bytes`);
    const data = await readFile(file);
    const sha256 = `sha256:${createHash("sha256").update(data).digest("hex")}`;
    if (sha256 !== named) throw new Error(`${ARCHIVE} is ${sha256} and mikan.addon.json names ${named}: run mikan-addon pack after a change of the pages`);
    return { sha256, data };
  }
  throw new Error(`${ARCHIVE} is not beside the program, and the manifest has contributes.ui`);
}

/** Gives the panel the bundle of the pages. */
export class BundleUpload {
  readonly #transport: Transport;
  readonly #session: Session;
  readonly #status: Status;
  readonly #log: Logger;
  readonly #bundle: Bundle | undefined;

  constructor(transport: Transport, session: Session, status: Status, log: Logger, bundle: Bundle | undefined) {
    this.#transport = transport;
    this.#session = session;
    this.#status = status;
    this.#log = log;
    this.#bundle = bundle;
  }

  /**
   * Uploads the bundle whenever a session says the panel has none, beside the polls. A bundle the
   * panel refuses is not sent again: it would refuse it again.
   */
  async run(scope: Scope): Promise<void> {
    for (;;) {
      const { state } = this.#session;
      if (state?.wantsBundle && !(await this.#upload(scope))) return;
      if (this.#session.state === state) await this.#session.news.wait(scope.signal);
    }
  }

  /** Uploads the bundle and tells whether it may be asked for again. */
  async #upload(scope: Scope): Promise<boolean> {
    if (this.#bundle === undefined) {
      this.#log.error("the panel asks for the bundle of the pages, and the addon carries none: run mikan-addon pack");
      this.#status.report(STATUS, MESSAGE);
      return false;
    }
    const call: PanelCall = {
      op: "put-addon-ui-bundle",
      method: "PUT",
      path: "/api/v1/addon/ui/bundle",
      body: this.#bundle.data,
      contentType: "application/octet-stream",
      repeat: true,
      attempts: 1,
      timeoutMs: UPLOAD_TIMEOUT_MS,
    };
    const pauses = new Backoff(UPLOAD_PAUSE_MAX_MS);
    for (;;) {
      try {
        await this.#transport.do(scope, call);
        this.#status.clear(STATUS);
        return true;
      } catch (err) {
        if (scope.aborted || this.#session.fatal !== undefined) return false;
        if (isFinal(err)) {
          this.#log.error("the panel refuses the bundle of the pages", { reason: err });
          this.#status.report(STATUS, MESSAGE);
          return false;
        }
        const pause = Math.max(pauses.next(), err instanceof ApiError ? err.retryAfterMs : 0);
        this.#log.warn("the bundle of the pages is not uploaded yet", { reason: err, again_in_ms: pause });
        await sleep(pause, scope.signal);
      }
    }
  }
}

const isFinal = (err: unknown): boolean =>
  err instanceof ApiError && (["body_too_large", "bundle_invalid"].includes(err.code) || err.status === 413 || err.status === 422);
