import type { Bridge } from "./bridge.js";
import { refusal } from "./error.js";
import { HTTP_CALL, requestParams, type RequestOptions } from "./fetch.js";
import { BRIDGE_FILE_TYPES, BRIDGE_MESSAGES, type BridgeAnswers, type BridgeFileType, type BridgeRequests, type BridgeScreen } from "./gen/bridge.js";
import type { Lang, Look, Theme } from "./theme.js";

/** What init says beside the look. */
export type Opening = {
  readonly page: string | undefined;
  readonly role: "owner" | "support" | undefined;
  readonly caps: readonly string[];
};

export type CallOptions = {
  /** How long to wait for the addon, from 300 to 15000; 10000 by default. */
  deadlineMs?: number;
};

export type ConfirmOptions = {
  title?: string;
  /** The label of the button that agrees. */
  action?: string;
  /** The button that agrees is red. */
  danger?: boolean;
};

type LookListeners = { theme: Set<(theme: Theme) => void>; lang: Set<(lang: Lang) => void> };

/** How long the panel waits for the addon when the page does not say. */
const DEADLINE_MS = 10_000;
/** What the way to the panel and back may take over the deadline: the panel's own answer to a late addon is the better one. */
const ANSWER_GRACE_MS = 5000;
const TOAST_MAX = BRIDGE_MESSAGES.toast.fields.text.max;
const HEIGHT_MAX = BRIDGE_MESSAGES.resize.fields.height.max;

/** The panel around the page. Every promise of it is rejected with a PanelError. */
export class Panel {
  /** The id of the page that is open, from contributes.ui.pages. */
  readonly page: string | undefined;
  /** Who opened the page: the admin or a support operator. */
  readonly role: "owner" | "support" | undefined;
  /** The names of the bridge's messages this panel takes; the rest are refused with unsupported. */
  readonly caps: readonly string[];
  readonly #bridge: Bridge;
  readonly #listeners: LookListeners = { theme: new Set(), lang: new Set() };
  #look: Look;
  #height = 0;

  /** @internal connect() makes one. */
  constructor(bridge: Bridge, opening: Opening, look: Look) {
    this.#bridge = bridge;
    this.page = opening.page;
    this.role = opening.role;
    this.caps = opening.caps;
    this.#look = look;
  }

  get lang(): Lang {
    return this.#look.lang;
  }

  get theme(): Theme {
    return this.#look.theme;
  }

  /** Calls listener after each change of the panel's theme or language; the function it gives stops that. */
  on(event: "theme", listener: (theme: Theme) => void): () => void;
  on(event: "lang", listener: (lang: Lang) => void): () => void;
  on(event: "theme" | "lang", listener: ((theme: Theme) => void) | ((lang: Lang) => void)): () => void {
    const listeners = this.#listeners[event] as Set<typeof listener>;
    listeners.add(listener);
    return () => void listeners.delete(listener);
  }

  /** @internal The panel has changed its look. */
  update(look: Look): void {
    const before = this.#look;
    this.#look = look;
    if (JSON.stringify(look.theme) !== JSON.stringify(before.theme)) for (const listener of this.#listeners.theme) listener(look.theme);
    if (look.lang !== before.lang) for (const listener of this.#listeners.lang) listener(look.lang);
  }

  /** Calls the addon: method and params are its own, params any JSON value. Eight calls are on their way at once, the next ones wait. */
  async call<T = unknown>(method: string, params?: unknown, { deadlineMs = DEADLINE_MS }: CallOptions = {}): Promise<T> {
    const call = { method, params: asJSON(params), deadline_ms: deadlineMs };
    return (await this.#bridge.call(call, deadlineMs + ANSWER_GRACE_MS)) as T;
  }

  /** Sends a request to the addon's HTTP routes and gives the body of an answer 2xx; any other rejects with the code in its body. */
  fetch<T = unknown>(path: string, options: RequestOptions = {}): Promise<T> {
    return this.call<T>(HTTP_CALL, requestParams(path, options), options);
  }

  /** Shows a line of plain text over the panel. The panel shows three in five seconds and drops the rest. */
  toast(text: string, kind: "ok" | "error" = "ok"): void {
    if (text) this.#bridge.tell("toast", { text: shortened(text, TOAST_MAX), kind });
  }

  /** Tells the height of the content in CSS pixels, for the frame to be as high. */
  resize(height: number): void {
    const whole = Math.min(HEIGHT_MAX, Math.max(1, Math.ceil(height)));
    // An observer reports many times what has not changed, and a page that talks too much is closed.
    if (Number.isNaN(whole) || whole === this.#height) return;
    this.#height = whole;
    this.#bridge.tell("resize", { height: whole });
  }

  /** Asks the admin in a dialog of the panel; true: they agreed. */
  confirm(text: string, { title, action, danger }: ConfirmOptions = {}): Promise<boolean> {
    return this.#accepted("confirm", { text, title, action, danger });
  }

  // The panel takes the four below only right after a click: call them in its handler, before any await.

  /** Opens another page of the addon or a screen of the panel; false: the admin would rather stay. */
  navigate(target: { page: string } | { screen: BridgeScreen }): Promise<boolean> {
    return this.#accepted("navigate", target);
  }

  /** Copies text once the admin agrees in a dialog of the panel; false: they did not. */
  copy(text: string): Promise<boolean> {
    return this.#accepted("copy", { text });
  }

  /** Saves a file once the admin agrees: text as .txt, .csv or .json, bytes as .png. The type is by the name's extension. */
  async download(name: string, content: string | ArrayBuffer | Uint8Array): Promise<boolean> {
    const mime = fileType(name);
    if (!mime) throw refusal("bad_message", `download: a name ends with one of .${Object.values(BRIDGE_FILE_TYPES).join(", .")}`);
    return this.#accepted("download", { name, mime, ...(typeof content === "string" ? { text: content } : { bytes: asBuffer(content) }) });
  }

  /** Opens an https link in a new tab once the admin agrees: to t.me or a host of contributes.bot.links. */
  openExternal(url: string | URL): Promise<boolean> {
    return this.#accepted("open_external", { url: String(url) });
  }

  async #accepted<T extends Exclude<keyof BridgeAnswers, "rpc">>(type: T, fields: BridgeRequests[T]): Promise<boolean> {
    return (await this.#bridge.ask(type, fields)).accepted === true;
  }
}

/** value as JSON has it: what a framework wraps its state in cannot be sent as it is. */
function asJSON(value: unknown): unknown {
  try {
    const text = JSON.stringify(value) as string | undefined;
    return text === undefined ? undefined : JSON.parse(text);
  } catch (cause) {
    throw refusal("bad_message", "the params are no JSON value", cause);
  }
}

/** text of at most max characters, a longer one with an ellipsis for its end. */
function shortened(text: string, max: number): string {
  if (text.length <= max) return text;
  // Half of a surrogate pair would be left where the cut falls into one.
  return `${text.slice(0, max - 1).replace(/[\uD800-\uDBFF]$/, "")}…`;
}

function fileType(name: string): BridgeFileType | undefined {
  const types = Object.entries(BRIDGE_FILE_TYPES) as [BridgeFileType, string][];
  return types.find(([, extension]) => name.toLowerCase().endsWith(`.${extension}`))?.[0];
}

/** The bytes alone: a view may be of a part of its buffer. */
function asBuffer(content: ArrayBuffer | Uint8Array): ArrayBuffer {
  return content instanceof ArrayBuffer ? content : new Uint8Array(content).buffer;
}
