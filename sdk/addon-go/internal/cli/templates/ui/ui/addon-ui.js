// src/gen/bridge.ts
var BRIDGE_VERSION = 3;
var BRIDGE_LIMITS = { rpcInFlight: 8, dialogs: 1, toasts: 3, toastsWindowMs: 5e3, messagesPerSecond: 300, idLength: 64 };
var BRIDGE_MESSAGES = {
  rpc: {
    phase: 1,
    gesture: false,
    answered: true,
    shells: ["admin_page", "admin_slot", "miniapp"],
    oneOf: [],
    fields: {
      method: { type: "string", required: true, min: 1, max: 64, pattern: "^[A-Za-z0-9_.-]+$" },
      params: { type: "json", max: 26e4 },
      deadline_ms: { type: "integer", min: 300, max: 15e3 }
    }
  },
  resize: {
    phase: 1,
    gesture: false,
    answered: false,
    shells: ["admin_page", "admin_slot", "miniapp"],
    oneOf: [],
    fields: {
      height: { type: "integer", required: true, min: 1, max: 1e4 }
    }
  },
  toast: {
    phase: 1,
    gesture: false,
    answered: false,
    shells: ["admin_page", "admin_slot", "miniapp"],
    oneOf: [],
    fields: {
      text: { type: "string", required: true, min: 1, max: 200 },
      kind: { type: "enum", values: ["ok", "error"] }
    }
  },
  confirm: {
    phase: 1,
    gesture: false,
    answered: true,
    shells: ["admin_page", "admin_slot", "miniapp"],
    oneOf: [],
    fields: {
      text: { type: "string", required: true, min: 1, max: 1e3 },
      title: { type: "string", min: 1, max: 100 },
      action: { type: "string", min: 1, max: 40 },
      danger: { type: "boolean" }
    }
  },
  navigate: {
    phase: 1,
    gesture: true,
    answered: true,
    shells: ["admin_page", "admin_slot"],
    oneOf: ["page", "screen"],
    fields: {
      page: { type: "string", min: 1, max: 32 },
      screen: { type: "enum", values: ["overview", "users", "tariffs", "nodes", "payments", "addons", "diagnostics"] }
    }
  },
  copy: {
    phase: 1,
    gesture: true,
    answered: true,
    shells: ["admin_page", "admin_slot", "miniapp"],
    oneOf: [],
    fields: {
      text: { type: "string", required: true, min: 1, max: 2e4, pattern: "^[^\\x00-\\x08\\x0B\\x0C\\x0E-\\x1F\\x7F-\\x9F]*$" }
    }
  },
  download: {
    phase: 1,
    gesture: true,
    answered: true,
    shells: ["admin_page", "admin_slot"],
    oneOf: ["text", "bytes"],
    fields: {
      name: { type: "string", required: true, min: 1, max: 120, pattern: "^[\\p{L}\\p{N}][\\p{L}\\p{M}\\p{N} ._()-]*$" },
      mime: { type: "enum", required: true, values: ["text/plain", "text/csv", "application/json", "image/png"] },
      text: { type: "string", max: 1e7 },
      bytes: { type: "bytes", min: 1, max: 1e7 }
    }
  },
  open_external: {
    phase: 1,
    gesture: true,
    answered: true,
    shells: ["admin_page", "admin_slot", "miniapp", "route_page"],
    oneOf: [],
    fields: {
      url: { type: "string", required: true, min: 1, max: 2048 }
    }
  },
  intent: {
    phase: 2,
    gesture: true,
    answered: false,
    shells: ["admin_page", "admin_slot"],
    oneOf: [],
    fields: {}
  },
  checkout: {
    phase: 2,
    gesture: true,
    answered: false,
    shells: ["miniapp"],
    oneOf: [],
    fields: {
      payment: { type: "integer", required: true }
    }
  },
  credential: {
    phase: 2,
    gesture: true,
    answered: false,
    shells: ["miniapp"],
    oneOf: [],
    fields: {
      kind: { type: "enum", required: true, values: ["sub_link", "happ_link", "qr"] },
      user: { type: "integer", required: true }
    }
  },
  telegram: {
    phase: 2,
    gesture: false,
    answered: false,
    shells: ["miniapp"],
    oneOf: [],
    fields: {}
  }
};
var BRIDGE_ERRORS = {
  /** A required field is missing, or a value is out of the table. */
  bad_message: { status: 400, retry: false },
  /** A message that takes a gesture came without a click: send it right from the click's handler. */
  no_gesture: { status: 403, retry: false },
  /** Navigate to a page the addon has not. */
  target_denied: { status: 403, retry: false },
  /** The link's host is not in contributes.bot.links, or the address is not https. */
  link_host_denied: { status: 403, retry: false },
  /** Another dialog of this page is open. */
  busy: { status: 409, retry: true },
  /** A text, the params of a call or a file over the limit. */
  body_too_large: { status: 413, retry: false },
  /** As many calls are on their way as may be, or too many came within a second. */
  rate_limited: { status: 429, retry: true },
  /** It did not work out: the browser did not let what the admin agreed to be copied, or the panel failed at the call (status is its own then). */
  failed: { status: 500, retry: true },
  /** The message is not in caps. */
  unsupported: { status: 501, retry: false },
  /** The panel did not answer the call. */
  network: { status: 0, retry: true }
};
var BRIDGE_FILE_TYPES = { "application/json": "json", "image/png": "png", "text/csv": "csv", "text/plain": "txt" };
var BRIDGE_THEME_TOKENS = ["bg", "surface", "surface_soft", "hover", "border", "text", "text_soft", "text_muted", "accent", "accent_soft", "accent_text", "fill", "on_fill", "ok", "ok_soft", "warn", "warn_soft", "danger", "danger_soft", "on_danger", "info", "info_soft", "code_bg", "code_text"];

// src/error.ts
var PanelError = class extends Error {
  name = "PanelError";
  /** A code of the bridge's or the errors reference; without status, the addon's own. */
  code;
  /** The status of the panel's refusal, as of HTTP; 0: the panel did not answer. The addon's own failure has none. */
  status;
  /** Whether the same may pass later. */
  retry;
  /** In how many seconds to try again, when the panel knows. */
  retryAfterS;
  constructor(error, options) {
    super(options?.message ?? error.code, { cause: options?.cause });
    this.code = error.code;
    this.status = error.status;
    this.retry = error.retry;
    this.retryAfterS = error.retry_after_s;
  }
};
function refusal(code, message, cause) {
  return new PanelError({ code, ...BRIDGE_ERRORS[code] }, { message, cause });
}

// src/bridge.ts
var CALLS_PER_SECOND = Math.floor(BRIDGE_LIMITS.messagesPerSecond / 2);
var SECOND_MS = 1e3;
var Bridge = class {
  #port;
  #waiting = /* @__PURE__ */ new Map();
  #queue = [];
  #lastId = 0;
  #calls = 0;
  #sentAt = [];
  #paused = false;
  /** onUpdate gets the panel's message update as it came. */
  constructor(port, onUpdate) {
    this.#port = port;
    port.onmessage = ({ data }) => {
      if (!isObject(data)) return;
      if (data.type === "update") onUpdate(data);
      else this.#answered(data);
    };
  }
  /** Sends a message the panel does not answer. */
  tell(type, fields) {
    this.#port.postMessage({ type, ...fields });
  }
  /**
   * Sends a message at once, for a click counts only for a moment, and waits for its answer: without
   * timeoutMs as long as it takes, since the admin may be reading the panel's dialog.
   */
  ask(type, fields, timeoutMs) {
    return new Promise((resolve, reject) => {
      const id = ++this.#lastId;
      try {
        this.#port.postMessage({ type, id, ...fields });
      } catch (cause) {
        reject(refusal("bad_message", `${type}: a field holds what cannot be sent`, cause));
        return;
      }
      const waiting = { type, resolve, reject };
      if (timeoutMs !== void 0) waiting.timer = setTimeout(() => this.#expired(id), timeoutMs);
      this.#waiting.set(id, waiting);
    });
  }
  /** Calls the addon. A call over what may be on its way waits its turn, and its time starts then. */
  call(fields, timeoutMs) {
    return new Promise((resolve, reject) => {
      this.#queue.push(() => {
        this.ask("rpc", fields, timeoutMs).then((answer) => resolve(answer.result), reject).finally(() => {
          this.#calls -= 1;
          this.#sendCalls();
        });
      });
      this.#sendCalls();
    });
  }
  #sendCalls() {
    while (!this.#paused && this.#calls < BRIDGE_LIMITS.rpcInFlight) {
      const send = this.#queue.shift();
      if (!send) return;
      this.#calls += 1;
      send();
      this.#pace();
    }
  }
  /** Counts a call, and holds the next ones back for as long as the last second is full. */
  #pace() {
    const now = performance.now();
    this.#sentAt = this.#sentAt.filter((at) => now - at < SECOND_MS);
    this.#sentAt.push(now);
    if (this.#sentAt.length < CALLS_PER_SECOND) return;
    this.#paused = true;
    setTimeout(() => {
      this.#paused = false;
      this.#sendCalls();
    }, SECOND_MS - (now - this.#sentAt[0]));
  }
  #answered(data) {
    const waiting = this.#waiting.get(data.id);
    if (!waiting || data.type !== `${waiting.type}.result`) return;
    this.#forget(data.id, waiting);
    if (data.ok === true) waiting.resolve(data);
    else waiting.reject(new PanelError(readError(data.error)));
  }
  #expired(id) {
    const waiting = this.#waiting.get(id);
    if (!waiting) return;
    this.#forget(id, waiting);
    waiting.reject(refusal("network", `${waiting.type}: the panel did not answer`));
  }
  #forget(id, waiting) {
    clearTimeout(waiting.timer);
    this.#waiting.delete(id);
  }
};
function isObject(v) {
  return typeof v === "object" && v !== null;
}
function readError(error) {
  if (!isObject(error) || typeof error.code !== "string") return { code: "failed", retry: false };
  return {
    code: error.code,
    retry: error.retry === true,
    ...typeof error.status === "number" && { status: error.status },
    ...typeof error.retry_after_s === "number" && { retry_after_s: error.retry_after_s }
  };
}

// src/fetch.ts
var HTTP_CALL = "http";
function requestParams(path, { method, body }) {
  return { method: method ?? (body === void 0 ? "GET" : "POST"), path, body };
}

// src/panel.ts
var DEADLINE_MS = 1e4;
var ANSWER_GRACE_MS = 5e3;
var TOAST_MAX = BRIDGE_MESSAGES.toast.fields.text.max;
var HEIGHT_MAX = BRIDGE_MESSAGES.resize.fields.height.max;
var Panel = class {
  /** The id of the page that is open, from contributes.ui.pages. */
  page;
  /** Who opened the page: the admin or a support operator. */
  role;
  /** The names of the bridge's messages this panel takes; the rest are refused with unsupported. */
  caps;
  #bridge;
  #listeners = { theme: /* @__PURE__ */ new Set(), lang: /* @__PURE__ */ new Set() };
  #look;
  #height = 0;
  /** @internal connect() makes one. */
  constructor(bridge, opening, look) {
    this.#bridge = bridge;
    this.page = opening.page;
    this.role = opening.role;
    this.caps = opening.caps;
    this.#look = look;
  }
  get lang() {
    return this.#look.lang;
  }
  get theme() {
    return this.#look.theme;
  }
  on(event, listener) {
    const listeners = this.#listeners[event];
    listeners.add(listener);
    return () => void listeners.delete(listener);
  }
  /** @internal The panel has changed its look. */
  update(look) {
    const before = this.#look;
    this.#look = look;
    if (JSON.stringify(look.theme) !== JSON.stringify(before.theme)) for (const listener of this.#listeners.theme) listener(look.theme);
    if (look.lang !== before.lang) for (const listener of this.#listeners.lang) listener(look.lang);
  }
  /** Calls the addon: method and params are its own, params any JSON value. Eight calls are on their way at once, the next ones wait. */
  async call(method, params, { deadlineMs = DEADLINE_MS } = {}) {
    const call = { method, params: asJSON(params), deadline_ms: deadlineMs };
    return await this.#bridge.call(call, deadlineMs + ANSWER_GRACE_MS);
  }
  /** Sends a request to the addon's HTTP routes and gives the body of an answer 2xx; any other rejects with the code in its body. */
  fetch(path, options = {}) {
    return this.call(HTTP_CALL, requestParams(path, options), options);
  }
  /** Shows a line of plain text over the panel. The panel shows three in five seconds and drops the rest. */
  toast(text, kind = "ok") {
    if (text) this.#bridge.tell("toast", { text: shortened(text, TOAST_MAX), kind });
  }
  /** Tells the height of the content in CSS pixels, for the frame to be as high. */
  resize(height) {
    const whole = Math.min(HEIGHT_MAX, Math.max(1, Math.ceil(height)));
    if (Number.isNaN(whole) || whole === this.#height) return;
    this.#height = whole;
    this.#bridge.tell("resize", { height: whole });
  }
  /** Asks the admin in a dialog of the panel; true: they agreed. */
  confirm(text, { title, action, danger } = {}) {
    return this.#accepted("confirm", { text, title, action, danger });
  }
  // The panel takes the four below only right after a click: call them in its handler, before any await.
  /** Opens another page of the addon or a screen of the panel; false: the admin would rather stay. */
  navigate(target) {
    return this.#accepted("navigate", target);
  }
  /** Copies text once the admin agrees in a dialog of the panel; false: they did not. */
  copy(text) {
    return this.#accepted("copy", { text });
  }
  /** Saves a file once the admin agrees: text as .txt, .csv or .json, bytes as .png. The type is by the name's extension. */
  async download(name, content) {
    const mime = fileType(name);
    if (!mime) throw refusal("bad_message", `download: a name ends with one of .${Object.values(BRIDGE_FILE_TYPES).join(", .")}`);
    return this.#accepted("download", { name, mime, ...typeof content === "string" ? { text: content } : { bytes: asBuffer(content) } });
  }
  /** Opens an https link in a new tab once the admin agrees: to t.me or a host of contributes.bot.links. */
  openExternal(url) {
    return this.#accepted("open_external", { url: String(url) });
  }
  async #accepted(type, fields) {
    return (await this.#bridge.ask(type, fields)).accepted === true;
  }
};
function asJSON(value) {
  try {
    const text = JSON.stringify(value);
    return text === void 0 ? void 0 : JSON.parse(text);
  } catch (cause) {
    throw refusal("bad_message", "the params are no JSON value", cause);
  }
}
function shortened(text, max) {
  if (text.length <= max) return text;
  return `${text.slice(0, max - 1).replace(/[\uD800-\uDBFF]$/, "")}\u2026`;
}
function fileType(name) {
  const types = Object.entries(BRIDGE_FILE_TYPES);
  return types.find(([, extension]) => name.toLowerCase().endsWith(`.${extension}`))?.[0];
}
function asBuffer(content) {
  return content instanceof ArrayBuffer ? content : new Uint8Array(content).buffer;
}

// src/theme.ts
function readLook({ lang, theme }) {
  const { scheme, tokens } = isObject(theme) ? theme : {};
  const sent = isObject(tokens) ? tokens : {};
  const known = BRIDGE_THEME_TOKENS.filter((token) => typeof sent[token] === "string").map((token) => [token, sent[token]]);
  return { lang: lang === "ru" ? "ru" : "en", theme: { scheme: scheme === "dark" ? "dark" : "light", tokens: Object.fromEntries(known) } };
}
function cssVariable(token) {
  return `--mikan-${token.replaceAll("_", "-")}`;
}
function applyLook({ lang, theme }, root) {
  root.lang = lang;
  root.style.colorScheme = theme.scheme;
  for (const token of BRIDGE_THEME_TOKENS) {
    const colour = theme.tokens[token];
    if (colour === void 0) root.style.removeProperty(cssVariable(token));
    else root.style.setProperty(cssVariable(token), colour);
  }
}

// src/connect.ts
var INIT_WAIT_MS = 1e4;
var arrived = typeof window === "undefined" ? void 0 : awaitInit(window);
arrived?.catch(() => void 0);
function connect() {
  if (!arrived || window.parent === window) return Promise.reject(refusal("network", "the page is not in a frame of the panel"));
  return new Promise((resolve, reject) => {
    let timer;
    const wait = () => {
      timer = setTimeout(() => reject(refusal("network", "no init from the panel: load this script from index.html, not later")), INIT_WAIT_MS);
    };
    if (document.readyState === "complete") wait();
    else window.addEventListener("load", wait, { once: true });
    arrived.then(resolve, reject).finally(() => {
      window.removeEventListener("load", wait);
      clearTimeout(timer);
    });
  });
}
function awaitInit(page) {
  return new Promise((resolve, reject) => {
    const onMessage = ({ source, data, ports }) => {
      const [port] = ports;
      if (source !== page.parent || source === page || !isObject(data) || data.type !== "init" || !port || ports.length !== 1) return;
      page.removeEventListener("message", onMessage);
      if (data.bridge === BRIDGE_VERSION) resolve(open(data, port, page.document.documentElement));
      else reject(refusal("unsupported", `the panel speaks version ${String(data.bridge)} of the bridge, this page ${BRIDGE_VERSION}`));
    };
    page.addEventListener("message", onMessage);
  });
}
function open(init, port, root) {
  const look = readLook(init);
  applyLook(look, root);
  const bridge = new Bridge(port, (data) => {
    const changed = readLook(data);
    applyLook(changed, root);
    panel.update(changed);
  });
  const panel = new Panel(bridge, readOpening(init), look);
  return panel;
}
function readOpening({ page, role, caps }) {
  return {
    page: typeof page === "string" ? page : void 0,
    role: role === "owner" || role === "support" ? role : void 0,
    caps: Array.isArray(caps) ? caps.filter((cap) => typeof cap === "string") : []
  };
}
export {
  PanelError,
  connect
};
