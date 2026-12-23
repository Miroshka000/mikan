// The panel's end of the bridge to an addon's page, without the DOM (spec/addons/bridge.yaml, §8.6):
// when the page gets its port, and what comes of each message of it. The page is somebody else's
// code in a frame with no origin of its own: the port is all it has of the panel, and of what it
// says the panel does only what the table names (addon-bridge-read.ts), asking the admin wherever
// something leaves the page. The screen around the frame does the rest (addon-page-bridge.ts).
import { BRIDGE_ERRORS, BRIDGE_FILE_TYPES, BRIDGE_LIMITS, BRIDGE_LINK_HOSTS, BRIDGE_VERSION, type BridgeAnswers, type BridgeError, type BridgeErrorCode, type BridgeEvents, type BridgeRequests, type BridgeScreen } from "../../gen/bridge";
import { plainLine, plainText } from "../../lib/plain-text";
import { CAPS, readFields, readHead, type FieldsOf, type Head, type TakenType } from "./addon-bridge-read";

/**
 * Whose the last click was. The browser says only that one was lately, in the panel or in a frame
 * of it: unsure is a click that may have been the panel's own, such as the one that opened the page.
 */
export type Gesture = "frame" | "unsure" | "none";

/** Where a page asks to go: another page of its addon, or a screen of the panel. */
export type Target = { page: string } | { screen: BridgeScreen };

/** What a page asks of the admin. The panel's own dialog puts it, with the addon's name; a text left empty is for the dialog to fill in. */
export type Question =
  | { kind: "confirm"; text: string; title: string; action: string; danger: boolean }
  | { kind: "copy"; text: string }
  | { kind: "download"; name: string; content: Blob }
  | { kind: "open"; url: string; host: string }
  | { kind: "go"; target: Target };

/** How a dialog ended. failed: the admin agreed, and the browser did not let it be done. */
export type Reply = "accepted" | "declined" | "failed";

/** What a message is answered with. */
type Outcome<T extends keyof BridgeAnswers> = ({ ok: true } & BridgeAnswers[T]) | { ok: false; error: BridgeError };

/** Why a page lost its bridge by its own doing: its document changed, or it would not stop talking. */
export type Ending = "left" | "flood";

/** The screen around the frame, as the bridge asks things of it. */
export type BridgeShell = {
  /** The page in the frame, the pages of its addon, and the hosts its links may lead to. */
  page: string;
  pages: readonly string[];
  links: readonly string[];
  role: "owner" | "support";
  /** The language and the theme of the panel now. */
  look: () => BridgeEvents["update"];
  gesture: () => Gesture;
  call: (call: BridgeRequests["rpc"], signal: AbortSignal) => Promise<Outcome<"rpc">>;
  resize: (height: number) => void;
  toast: (text: string, kind: "ok" | "error") => void;
  /** Puts the question; what the admin agreed to is done by the time it is accepted, but for confirm and go. again: he has just said no to one. */
  ask: (question: Question, again: boolean) => Promise<Reply>;
  go: (target: Target) => void;
  /** The page has said something for the first time: it is alive. */
  heard: () => void;
  /** The bridge is over, and so is the frame. */
  ended: (why: Ending) => void;
  now: () => number;
};

/** The window of a frame: a message to it with a port is all the panel does with one. */
type FrameWindow = { postMessage: (message: object, targetOrigin: string, transfer: Transferable[]) => void };

export type Bridge = {
  /** A document of the frame has loaded; frame is its window, null once the frame is gone. */
  loaded: (frame: FrameWindow | null) => void;
  /** The document is on its way out, though no load tells of it. */
  left: () => void;
  /** The theme or the language of the panel has changed. */
  update: () => void;
  close: () => void;
};

/**
 * The address of a frame as the panel's API gives it, for an admin panel open at here, and whether it
 * is on the panel's own origin (the path /_a/). An address on the addons' domain gets the port of
 * the admin panel when it has none: a proxy may have kept the port from the panel.
 */
export function frameSource(address: string, here: Pick<Location, "href" | "origin" | "port">): { url: string; own: boolean } {
  const url = new URL(address, here.href);
  const own = url.origin === here.origin;
  if (!own && !url.port) url.port = here.port;
  return { url: url.href, own };
}

/** A question within this time of a no is put with a way out of the page: one that asks on and on would hold the panel under its dialogs. */
const AGAIN_MS = 3000;

type Answered = TakenType & keyof BridgeAnswers;
/** What a message comes to. */
type Handler<T extends TakenType> = {
  /** Why no message of the type is taken just now: it is not even read then. */
  refuses?: () => BridgeErrorCode | undefined;
  /** The gesture is of a message that takes one, and then never none. */
  does: (fields: FieldsOf<T>, gesture: Gesture) => T extends Answered ? Outcome<T> | Promise<Outcome<T>> : void;
};
type Handlers = { [T in TakenType]: Handler<T> };

/**
 * The bridge of one frame element. The first document that loads in it, the one the panel opened,
 * gets the port, once. A sandbox lets a frame go elsewhere by itself, and any other document in it
 * is not the addon's signed page: the bridge ends with the first. That no other loads before it is not
 * seen from here: the policy of the admin panel (addon-frame-policy.ts) and the panel, which gives a
 * page to no frame that goes there by itself (uiserve), see to it.
 */
export function openBridge(shell: BridgeShell): Bridge {
  const life = new AbortController();
  const handlers = handlersOf(shell, life.signal);
  const mayTalk = atMost(BRIDGE_LIMITS.messagesPerSecond, 1000, shell.now);
  let port: MessagePort | undefined;
  let loads = 0;
  let silent = true;

  const close = () => {
    life.abort();
    port?.close();
  };
  const over = () => life.signal.aborted;
  const end = (why: Ending) => {
    if (over()) return;
    close();
    shell.ended(why);
  };
  const take = async (data: unknown) => {
    // A message on its way when the port closed still comes.
    if (over()) return;
    if (silent) shell.heard();
    silent = false;
    if (!mayTalk()) {
      end("flood");
      return;
    }
    const head = readHead(data);
    if (!head) return;
    const outcome = await outcomeOf(handlers, shell, head, data as Record<string, unknown>);
    if (head.id !== undefined) port?.postMessage({ type: `${head.type}.result`, id: head.id, ...outcome });
  };

  return {
    loaded(frame) {
      if (over()) return;
      loads += 1;
      if (loads > 1) {
        end("left");
        return;
      }
      if (!frame) return;
      const channel = new MessageChannel();
      port = channel.port1;
      port.onmessage = (ev: MessageEvent<unknown>) => void take(ev.data);
      const init: BridgeEvents["init"] = { bridge: BRIDGE_VERSION, page: shell.page, context: {}, ...shell.look(), role: shell.role, caps: CAPS };
      // The frame's origin is opaque, and no target names one; what is told here is no secret.
      frame.postMessage({ type: "init", ...init }, "*", [channel.port2]);
    },
    left: () => end("left"),
    update() {
      port?.postMessage({ type: "update", ...shell.look() });
    },
    close,
  };
}

/** Does what a message asks, and says what it is answered with; nothing for a message without an answer. */
async function outcomeOf(handlers: Handlers, shell: BridgeShell, head: Head, data: Record<string, unknown>): Promise<object | undefined> {
  if (!head.rule) return refusal("unsupported");
  const gesture = head.rule.gesture ? shell.gesture() : "none";
  if (head.rule.gesture && gesture === "none") return refusal("no_gesture");
  // One type at a time the compiler knows the fields of; readFields has read these by the rule of this very type.
  const handler = handlers[head.type as TakenType] as { refuses?: () => BridgeErrorCode | undefined; does: (fields: object, gesture: Gesture) => object | Promise<object> | undefined };
  const fields = handler.refuses?.() ?? readFields(head, data);
  return typeof fields === "string" ? refusal(fields) : handler.does(fields, gesture);
}

function handlersOf(shell: BridgeShell, signal: AbortSignal): Handlers {
  const dialogs = dialogsOf(shell);
  const mayToast = atMost(BRIDGE_LIMITS.toasts, BRIDGE_LIMITS.toastsWindowMs, shell.now);
  let calls = 0;
  /** A message the admin answers in a dialog of the panel. */
  const asks = <T extends "confirm" | "copy" | "download" | "open_external">(question: (fields: FieldsOf<T>) => Question | BridgeErrorCode) => ({
    refuses: dialogs.refuses,
    does: (fields: FieldsOf<T>) => {
      const asked = question(fields);
      return typeof asked === "string" ? refusal(asked) : dialogs.ask(asked);
    },
  });
  return {
    rpc: {
      refuses: () => (calls >= BRIDGE_LIMITS.rpcInFlight ? "rate_limited" : undefined),
      async does(call) {
        calls += 1;
        try {
          return await shell.call(call, signal);
        } finally {
          calls -= 1;
        }
      },
    },
    resize: { does: ({ height }) => shell.resize(height) },
    toast: {
      does({ text, kind = "ok" }) {
        const line = plainLine(text);
        if (line && mayToast()) shell.toast(line, kind);
      },
    },
    confirm: asks<"confirm">(confirmOf),
    copy: asks<"copy">(({ text }) => ({ kind: "copy", text })),
    download: asks<"download">(fileOf),
    open_external: asks<"open_external">(({ url }) => linkOf(url, [...BRIDGE_LINK_HOSTS, ...shell.links])),
    navigate: {
      async does({ page, screen }, gesture) {
        const target: Target = page === undefined ? { screen: screen! } : { page };
        if ("page" in target && !shell.pages.includes(target.page)) return refusal("target_denied");
        // It is open already: there is nothing to ask the admin of, nor a screen to put up.
        if ("page" in target && target.page === shell.page) return { ok: true, accepted: true };
        if (gesture !== "frame") {
          const asked = await dialogs.ask({ kind: "go", target });
          if (!asked.ok || !asked.accepted) return asked;
        }
        shell.go(target);
        return { ok: true, accepted: true };
      },
    },
  };
}

/** The dialogs of a page: one at a time, and with a way out of the page for one that follows a no at once. */
function dialogsOf(shell: BridgeShell) {
  let open = 0;
  let declinedAt = -Infinity;
  const refuses = () => (open >= BRIDGE_LIMITS.dialogs ? "busy" : undefined);
  const ask = async (question: Question): Promise<Outcome<"confirm">> => {
    const busy = refuses();
    if (busy) return refusal(busy);
    open += 1;
    const reply = await shell.ask(question, shell.now() - declinedAt < AGAIN_MS);
    open -= 1;
    if (reply === "failed") return refusal("failed");
    if (reply === "declined") declinedAt = shell.now();
    return { ok: true, accepted: reply === "accepted" };
  };
  return { refuses, ask };
}

/** Says yes to max calls within windowMs. */
function atMost(max: number, windowMs: number, now: () => number): () => boolean {
  let times: number[] = [];
  return () => {
    const at = now();
    times = times.filter((t) => at - t < windowMs);
    if (times.length >= max) return false;
    times.push(at);
    return true;
  };
}

function refusal(code: BridgeErrorCode): { ok: false; error: BridgeError } {
  return { ok: false, error: { code, ...BRIDGE_ERRORS[code] } };
}

function confirmOf(m: FieldsOf<"confirm">): Question | BridgeErrorCode {
  const text = plainText(m.text);
  // A question of invisible characters is one the admin would answer unread.
  return text ? { kind: "confirm", text, title: plainLine(m.title ?? ""), action: plainLine(m.action ?? ""), danger: m.danger ?? false } : "bad_message";
}

/** An address by https on one of hosts, by its exact name. What is shown and opened is the address as the browser read it. */
function linkOf(address: string, hosts: readonly string[]): Question | BridgeErrorCode {
  if (!URL.canParse(address)) return "link_host_denied";
  const url = new URL(address);
  // https://t.me@evil.example leads to evil.example, whatever it looks like.
  const plain = url.protocol === "https:" && url.username === "" && url.password === "";
  return plain && hosts.includes(url.hostname) ? { kind: "open", url: url.href, host: url.host } : "link_host_denied";
}

/** What a file of the type image/png begins with. */
const PNG_SIGNATURE = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];

/** A file of data. Its name ends with the extension of its type, by which a system opens it, and a picture is one. */
function fileOf(m: FieldsOf<"download">): Question | BridgeErrorCode {
  if (!m.name.toLowerCase().endsWith(`.${BRIDGE_FILE_TYPES[m.mime]}`)) return "bad_message";
  if (m.mime === "image/png") return m.bytes && isPNG(m.bytes) ? { kind: "download", name: m.name, content: new Blob([m.bytes], { type: m.mime }) } : "bad_message";
  return m.text === undefined ? "bad_message" : { kind: "download", name: m.name, content: new Blob([m.text], { type: `${m.mime};charset=utf-8` }) };
}

function isPNG(bytes: ArrayBuffer): boolean {
  const start = new Uint8Array(bytes, 0, Math.min(bytes.byteLength, PNG_SIGNATURE.length));
  return PNG_SIGNATURE.every((b, i) => start[i] === b);
}
