import { BRIDGE_ERRORS, type BridgeError, type BridgeErrorCode } from "./gen/bridge.js";

/** A no of the panel or of the addon to something the page asked for. */
export class PanelError extends Error {
  override readonly name = "PanelError";
  /** A code of the bridge's or the errors reference; without status, the addon's own. */
  readonly code: string;
  /** The status of the panel's refusal, as of HTTP; 0: the panel did not answer. The addon's own failure has none. */
  readonly status: number | undefined;
  /** Whether the same may pass later. */
  readonly retry: boolean;
  /** In how many seconds to try again, when the panel knows. */
  readonly retryAfterS: number | undefined;

  constructor(error: BridgeError, options?: { message?: string; cause?: unknown }) {
    super(options?.message ?? error.code, { cause: options?.cause });
    this.code = error.code;
    this.status = error.status;
    this.retry = error.retry;
    this.retryAfterS = error.retry_after_s;
  }
}

/** A refusal this side of the bridge makes, by the bridge's own code. */
export function refusal(code: BridgeErrorCode, message: string, cause?: unknown): PanelError {
  return new PanelError({ code, ...BRIDGE_ERRORS[code] }, { message, cause });
}
