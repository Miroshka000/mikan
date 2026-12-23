// The page's end of the bridge to the panel (spec §8.6), over the port init came with: what is
// asked, what it is answered with, and how much of it may be on its way. No DOM here.
import { PanelError, refusal } from "./error.js";
import { BRIDGE_LIMITS, type BridgeAnswers, type BridgeError, type BridgeRequests } from "./gen/bridge.js";

/** The messages the panel answers. */
type Asked = keyof BridgeAnswers;
/** The messages it does not. */
type Told = "resize" | "toast";

type Waiting = { type: Asked; resolve: (answer: unknown) => void; reject: (error: PanelError) => void; timer?: ReturnType<typeof setTimeout> };

/** The calls sent within a second at the most. The panel closes a page over messagesPerSecond, all its messages together: this leaves room for the rest. */
const CALLS_PER_SECOND = Math.floor(BRIDGE_LIMITS.messagesPerSecond / 2);
const SECOND_MS = 1000;

export class Bridge {
  readonly #port: MessagePort;
  readonly #waiting = new Map<number, Waiting>();
  readonly #queue: (() => void)[] = [];
  #lastId = 0;
  #calls = 0;
  #sentAt: number[] = [];
  #paused = false;

  /** onUpdate gets the panel's message update as it came. */
  constructor(port: MessagePort, onUpdate: (data: Record<string, unknown>) => void) {
    this.#port = port;
    port.onmessage = ({ data }: MessageEvent<unknown>) => {
      if (!isObject(data)) return;
      if (data.type === "update") onUpdate(data);
      else this.#answered(data);
    };
  }

  /** Sends a message the panel does not answer. */
  tell<T extends Told>(type: T, fields: BridgeRequests[T]): void {
    this.#port.postMessage({ type, ...fields });
  }

  /**
   * Sends a message at once, for a click counts only for a moment, and waits for its answer: without
   * timeoutMs as long as it takes, since the admin may be reading the panel's dialog.
   */
  ask<T extends Asked>(type: T, fields: BridgeRequests[T], timeoutMs?: number): Promise<BridgeAnswers[T]> {
    return new Promise((resolve, reject) => {
      const id = ++this.#lastId;
      try {
        this.#port.postMessage({ type, id, ...fields });
      } catch (cause) {
        reject(refusal("bad_message", `${type}: a field holds what cannot be sent`, cause));
        return;
      }
      const waiting: Waiting = { type, resolve: resolve as Waiting["resolve"], reject };
      if (timeoutMs !== undefined) waiting.timer = setTimeout(() => this.#expired(id), timeoutMs);
      this.#waiting.set(id, waiting);
    });
  }

  /** Calls the addon. A call over what may be on its way waits its turn, and its time starts then. */
  call(fields: BridgeRequests["rpc"], timeoutMs: number): Promise<unknown> {
    return new Promise((resolve, reject) => {
      this.#queue.push(() => {
        this.ask("rpc", fields, timeoutMs)
          .then((answer) => resolve(answer.result), reject)
          .finally(() => {
            this.#calls -= 1;
            this.#sendCalls();
          });
      });
      this.#sendCalls();
    });
  }

  #sendCalls(): void {
    while (!this.#paused && this.#calls < BRIDGE_LIMITS.rpcInFlight) {
      const send = this.#queue.shift();
      if (!send) return;
      this.#calls += 1;
      send();
      this.#pace();
    }
  }

  /** Counts a call, and holds the next ones back for as long as the last second is full. */
  #pace(): void {
    const now = performance.now();
    this.#sentAt = this.#sentAt.filter((at) => now - at < SECOND_MS);
    this.#sentAt.push(now);
    if (this.#sentAt.length < CALLS_PER_SECOND) return;
    this.#paused = true;
    setTimeout(() => {
      this.#paused = false;
      this.#sendCalls();
    }, SECOND_MS - (now - this.#sentAt[0]!));
  }

  #answered(data: Record<string, unknown>): void {
    const waiting = this.#waiting.get(data.id as number);
    if (!waiting || data.type !== `${waiting.type}.result`) return;
    this.#forget(data.id as number, waiting);
    if (data.ok === true) waiting.resolve(data);
    else waiting.reject(new PanelError(readError(data.error)));
  }

  #expired(id: number): void {
    const waiting = this.#waiting.get(id);
    if (!waiting) return;
    this.#forget(id, waiting);
    waiting.reject(refusal("network", `${waiting.type}: the panel did not answer`));
  }

  #forget(id: number, waiting: Waiting): void {
    clearTimeout(waiting.timer);
    this.#waiting.delete(id);
  }
}

export function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null;
}

function readError(error: unknown): BridgeError {
  if (!isObject(error) || typeof error.code !== "string") return { code: "failed", retry: false };
  return {
    code: error.code,
    retry: error.retry === true,
    ...(typeof error.status === "number" && { status: error.status }),
    ...(typeof error.retry_after_s === "number" && { retry_after_s: error.retry_after_s }),
  };
}
