import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { BRIDGE_ERRORS, BRIDGE_LIMITS, BRIDGE_MESSAGES, BRIDGE_THEME_TOKENS, type BridgeErrorCode, type BridgeTheme, type BridgeThemeToken } from "../../gen/bridge";
import { frameSource, openBridge, type BridgeShell, type Gesture, type Question, type Reply } from "./addon-bridge-model";
import { CAPS } from "./addon-bridge-read";

const theme: BridgeTheme = { scheme: "dark", tokens: Object.fromEntries(BRIDGE_THEME_TOKENS.map((t) => [t, "#123456"])) as Record<BridgeThemeToken, string> };
const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2]).buffer;

type Said = Record<string, unknown> & { type: string };
type Call = BridgeShell["call"];

/** The panel's side as a test sees it: what the bridge asked of it, and answers it can hold back. */
function panel(call: Mock<Call> = vi.fn<Call>(() => Promise.resolve({ ok: true, result: { total: 12 } }))) {
  let clock = 0;
  const gesture: { now: Gesture } = { now: "frame" };
  const asked: { question: Question; again: boolean; reply: (r: Reply) => void }[] = [];
  const shell = {
    page: "settings",
    role: "owner",
    pages: ["settings", "help"],
    links: ["acme.dev"],
    look: vi.fn<BridgeShell["look"]>(() => ({ lang: "ru", theme })),
    gesture: vi.fn(() => gesture.now),
    call,
    resize: vi.fn<BridgeShell["resize"]>(),
    toast: vi.fn<BridgeShell["toast"]>(),
    ask: vi.fn<BridgeShell["ask"]>((question, again) => new Promise((reply) => void asked.push({ question, again, reply }))),
    go: vi.fn<BridgeShell["go"]>(),
    heard: vi.fn<BridgeShell["heard"]>(),
    ended: vi.fn<BridgeShell["ended"]>(),
    now: () => clock,
  } satisfies BridgeShell;
  return { shell, asked, gesture, wait: (ms: number) => void (clock += ms) };
}

/** The window of the frame: what was posted to it, and the page's end of the bridge once it has one. */
function frameWindow() {
  const posted: { data: Said; origin: string; ports: MessagePort[] }[] = [];
  const said: Said[] = [];
  return {
    posted,
    said,
    postMessage(data: object, origin: string, transfer: Transferable[]) {
      const ports = transfer as MessagePort[];
      posted.push({ data: structuredClone(data) as Said, origin, ports });
      for (const port of ports) port.onmessage = (ev: MessageEvent<Said>) => void said.push(ev.data);
    },
    get port() {
      return posted[0]!.ports[0]!;
    },
  };
}

/** Lets what was posted through a channel arrive, and what follows it settle. */
const settled = async () => {
  for (let i = 0; i < 3; i++) await new Promise((r) => setTimeout(r));
};

let open: { frame: ReturnType<typeof frameWindow>; close: () => void }[] = [];
beforeEach(() => void (open = []));
// Node keeps a process while a port of it is open.
afterEach(() => open.forEach(({ frame, close }) => (close(), frame.posted.forEach((p) => p.ports.forEach((port) => port.close())))));

/** A page that has its bridge. */
function page(call?: Mock<Call>) {
  const p = panel(call);
  const frame = frameWindow();
  const bridge = openBridge(p.shell);
  bridge.loaded(frame);
  open.push({ frame, close: bridge.close });
  const say = async (...messages: unknown[]) => {
    for (const m of messages) frame.port.postMessage(m);
    await settled();
  };
  return { ...p, frame, bridge, say, answers: frame.said };
}

const refused = (type: string, id: unknown, code: BridgeErrorCode) => ({ type: `${type}.result`, id, ok: false, error: { code, ...BRIDGE_ERRORS[code] } });

describe("the port", () => {
  it("goes to the first load of the frame, once, with init", () => {
    const { frame, bridge } = page();
    expect(frame.posted).toHaveLength(1);
    const { data, origin, ports } = frame.posted[0]!;
    expect(origin).toBe("*");
    expect(ports).toHaveLength(1);
    expect(data).toEqual({ type: "init", bridge: 3, page: "settings", context: {}, lang: "ru", theme, role: "owner", caps: CAPS });
    // Nothing in it says where the admin panel is.
    expect(JSON.stringify(data)).not.toMatch(/https?:|\/secret/);
    bridge.close();
  });

  it("goes with the document: a second load ends the bridge and gives no other port", async () => {
    const { frame, bridge, shell, say, answers } = page();
    const closed = vi.fn();
    frame.port.addEventListener("close", closed);
    // What was on its way when the frame left is not taken either.
    frame.port.postMessage({ type: "rpc", id: 0, method: "x" });
    bridge.loaded(frame);
    expect(frame.posted).toHaveLength(1);
    expect(shell.ended).toHaveBeenCalledExactlyOnceWith("left");
    await settled();
    expect(closed).toHaveBeenCalledOnce();
    await say({ type: "rpc", id: 1, method: "x" }, { type: "toast", text: "x" });
    expect(shell.call).not.toHaveBeenCalled();
    expect(shell.toast).not.toHaveBeenCalled();
    expect(answers).toEqual([]);
    // Nor does a third, and the end is told once.
    bridge.loaded(frame);
    bridge.left();
    expect(frame.posted).toHaveLength(1);
    expect(shell.ended).toHaveBeenCalledOnce();
  });

  it("is taken back when the page tries to leave and no load tells of it", async () => {
    const { bridge, shell, say } = page();
    bridge.left();
    expect(shell.ended).toHaveBeenCalledExactlyOnceWith("left");
    await say({ type: "rpc", id: 1, method: "x" });
    expect(shell.call).not.toHaveBeenCalled();
  });

  it("is given to no frame that is gone, nor after the bridge is closed", () => {
    const p = panel();
    const frame = frameWindow();
    openBridge(p.shell).loaded(null);
    const closed = openBridge(p.shell);
    closed.close();
    closed.loaded(frame);
    closed.update();
    expect(frame.posted).toEqual([]);
    expect(p.shell.ended).not.toHaveBeenCalled();
  });

  it("does not take a load of no window for the page's own", () => {
    const p = panel();
    const frame = frameWindow();
    const bridge = openBridge(p.shell);
    bridge.loaded(null);
    bridge.loaded(frame);
    expect(frame.posted).toEqual([]);
    expect(p.shell.ended).toHaveBeenCalledExactlyOnceWith("left");
    bridge.close();
  });

  it("tells that the page is alive by its first message, whatever it is", async () => {
    const { shell, say } = page();
    expect(shell.heard).not.toHaveBeenCalled();
    await say("hello", { type: "resize", height: 10 });
    expect(shell.heard).toHaveBeenCalledOnce();
  });
});

describe("what the page may not say", () => {
  it("is refused by its id, and does nothing", async () => {
    const { shell, say, answers, asked } = page();
    await say(
      { type: "init", id: 1, bridge: 3 },
      { type: "intent", id: 2, kind: "scope.request" },
      { type: "credential", id: 3, kind: "sub_link", user: 1 },
      { type: "checkout", id: 4, payment: 1 },
      { type: "telegram", id: 5, method: "requestContact" },
      { type: "eval", id: 6, code: "alert(1)" },
      { type: "rpc", id: 7, method: "a b" },
    );
    expect(answers).toEqual([refused("init", 1, "unsupported"), refused("intent", 2, "unsupported"), refused("credential", 3, "unsupported"), refused("checkout", 4, "unsupported"), refused("telegram", 5, "unsupported"), refused("eval", 6, "unsupported"), refused("rpc", 7, "bad_message")]);
    expect(asked).toEqual([]);
    for (const f of [shell.call, shell.toast, shell.go, shell.resize]) expect(f).not.toHaveBeenCalled();
  });

  it("is dropped where there is nothing to answer", async () => {
    const { say, answers, shell } = page();
    await say(null, 1, "rpc", [], { type: "rpc", method: "x" }, { type: "toast", id: 1, text: "" }, { type: "resize", height: "10" }, { id: 1 });
    expect(answers).toEqual([]);
    expect(shell.call).not.toHaveBeenCalled();
  });

  it("closes the page once there is too much of it, and nothing after it is read", async () => {
    const { shell, say, answers, wait } = page();
    const many = (n: number) => Array.from({ length: n }, (_, id) => ({ type: "nothing", id }));
    await say(...many(BRIDGE_LIMITS.messagesPerSecond));
    expect(shell.ended).not.toHaveBeenCalled();
    wait(1000);
    await say(...many(BRIDGE_LIMITS.messagesPerSecond));
    expect(shell.ended).not.toHaveBeenCalled();
    expect(answers).toHaveLength(2 * BRIDGE_LIMITS.messagesPerSecond);
    await say({ type: "resize", height: 10 }, { type: "resize", height: 11 });
    expect(shell.ended).toHaveBeenCalledExactlyOnceWith("flood");
    expect(shell.resize).not.toHaveBeenCalled();
  });
});

describe("a call of the addon", () => {
  it("carries what the page said and nothing of its own about the caller", async () => {
    const { shell, say, answers } = page();
    await say({ type: "rpc", id: "a", method: "rules.list", params: { page: 2 }, deadline_ms: 15000, caller: { role: "owner" }, lang: "en", page: "help" });
    expect(shell.call).toHaveBeenCalledExactlyOnceWith({ method: "rules.list", params: { page: 2 }, deadline_ms: 15000 }, expect.any(AbortSignal));
    expect(answers).toEqual([{ type: "rpc.result", id: "a", ok: true, result: { total: 12 } }]);
  });

  it("brings the page the error of the addon or of the panel as it is", async () => {
    const error = { code: "addon_unavailable", retry: true, status: 503, retry_after_s: 5 };
    const { say, answers } = page(vi.fn<Call>(() => Promise.resolve({ ok: false, error })));
    await say({ type: "rpc", id: 1, method: "x" });
    expect(answers).toEqual([{ type: "rpc.result", id: 1, ok: false, error }]);
  });

  it("is one of eight at most, and the ninth is not even read", async () => {
    const pending: (() => void)[] = [];
    const { shell, say, answers } = page(vi.fn<Call>(() => new Promise((r) => void pending.push(() => r({ ok: true, result: null })))));
    await say(...Array.from({ length: 9 }, (_, id) => ({ type: "rpc", id, method: "x", params: id })));
    expect(shell.call).toHaveBeenCalledTimes(8);
    expect(answers).toEqual([refused("rpc", 8, "rate_limited")]);
    pending[0]!();
    await settled();
    await say({ type: "rpc", id: 9, method: "x" });
    expect(shell.call).toHaveBeenCalledTimes(9);
  });

  it("is called off with the page, and its answer goes nowhere", async () => {
    let signal: AbortSignal | undefined;
    let done: (() => void) | undefined;
    const { bridge, say, answers } = page(vi.fn<Call>((_, s) => ((signal = s), new Promise((r) => void (done = () => r({ ok: true, result: 1 }))))));
    await say({ type: "rpc", id: 1, method: "x" });
    expect(signal!.aborted).toBe(false);
    bridge.close();
    expect(signal!.aborted).toBe(true);
    done!();
    await settled();
    expect(answers).toEqual([]);
  });
});

describe("what the panel draws for the page", () => {
  it("is a toast of clean text, three in five seconds", async () => {
    const { shell, say, wait } = page();
    await say({ type: "toast", text: " Saved\u202e\n" }, { type: "toast", text: "No", kind: "error" }, { type: "toast", text: "\u200b" }, { type: "toast", text: "3" }, { type: "toast", text: "4" });
    expect(shell.toast.mock.calls).toEqual([["Saved", "ok"], ["No", "error"], ["3", "ok"]]);
    wait(BRIDGE_LIMITS.toastsWindowMs);
    await say({ type: "toast", text: "5" });
    expect(shell.toast).toHaveBeenCalledTimes(4);
  });

  it("is a height within the table's", async () => {
    const { shell, say } = page();
    await say({ type: "resize", height: 640 }, { type: "resize", height: 0 }, { type: "resize", height: 10_001 }, { type: "resize", height: 1e9 });
    expect(shell.resize.mock.calls).toEqual([[640]]);
  });

  it("is a question of clean text, answered by the admin's own click", async () => {
    const { say, answers, asked } = page();
    await say({ type: "confirm", id: 1, text: "Delete\u202e 5 rules?\n\n\n\nReally?", title: "\u200b", action: "Delete\n", danger: true });
    expect(asked[0]!.question).toEqual({ kind: "confirm", text: "Delete 5 rules?\n\nReally?", title: "", action: "Delete", danger: true });
    expect(answers).toEqual([]);
    asked[0]!.reply("accepted");
    await settled();
    await say({ type: "confirm", id: 2, text: "Again?" });
    expect(asked[1]!.question).toEqual({ kind: "confirm", text: "Again?", title: "", action: "", danger: false });
    asked[1]!.reply("declined");
    await settled();
    expect(answers).toEqual([
      { type: "confirm.result", id: 1, ok: true, accepted: true },
      { type: "confirm.result", id: 2, ok: true, accepted: false },
    ]);
    await say({ type: "confirm", id: 3, text: "\u200b \u2060" });
    expect(answers[2]).toEqual(refused("confirm", 3, "bad_message"));
  });

  it("is one dialog at a time", async () => {
    const { say, answers, asked } = page();
    await say({ type: "confirm", id: 1, text: "?" }, { type: "copy", id: 2, text: "x" }, { type: "confirm", id: 3, text: "?" });
    expect(asked).toHaveLength(1);
    expect(answers).toEqual([refused("copy", 2, "busy"), refused("confirm", 3, "busy")]);
    asked[0]!.reply("declined");
    await settled();
    await say({ type: "copy", id: 4, text: "x" });
    expect(asked).toHaveLength(2);
  });

  it("offers the way out of a page that asks again right after a no", async () => {
    const { say, asked, wait } = page();
    const next = async (reply: Reply, later: number) => {
      await say({ type: "confirm", id: 1, text: "?" });
      asked.at(-1)!.reply(reply);
      await settled();
      wait(later);
    };
    await next("accepted", 0);
    await next("declined", 100);
    await next("declined", 2999);
    await next("declined", 3000);
    await next("accepted", 0);
    expect(asked.map((a) => a.again)).toEqual([false, false, true, true, false]);
  });

  it("is answered with the browser's refusal of what the admin agreed to", async () => {
    const { say, answers, asked } = page();
    await say({ type: "copy", id: 1, text: "x" });
    asked[0]!.reply("failed");
    await settled();
    expect(answers).toEqual([refused("copy", 1, "failed")]);
  });
});

describe("what takes a gesture", () => {
  const takes = Object.entries(BRIDGE_MESSAGES).filter(([type, m]) => m.gesture && (CAPS as string[]).includes(type));
  const messages: Record<string, object> = {
    navigate: { screen: "users" },
    copy: { text: "x" },
    download: { name: "a.txt", mime: "text/plain", text: "x" },
    open_external: { url: "https://acme.dev/" },
  };

  it("does nothing without one, and asks nothing", async () => {
    expect(takes.map(([type]) => type).sort()).toEqual(Object.keys(messages).sort());
    const { gesture, say, answers, asked, shell } = page();
    gesture.now = "none";
    for (const type of Object.keys(messages)) await say({ type, id: type, ...messages[type] });
    // Not even a wrong one is looked into.
    await say({ type: "download", id: "wrong" });
    expect(answers).toEqual([...Object.keys(messages).map((type) => refused(type, type, "no_gesture")), refused("download", "wrong", "no_gesture")]);
    expect(asked).toEqual([]);
    expect(shell.go).not.toHaveBeenCalled();
  });

  it("asks nothing of a gesture for the rest", async () => {
    const { gesture, say, shell, asked } = page();
    gesture.now = "none";
    await say({ type: "rpc", id: 1, method: "x" }, { type: "toast", text: "x" }, { type: "resize", height: 5 }, { type: "confirm", id: 2, text: "?" });
    expect([shell.call, shell.toast, shell.resize].map((f) => f.mock.calls.length)).toEqual([1, 1, 1]);
    expect(asked).toHaveLength(1);
  });
});

describe("a way out of the page", () => {
  it("is a page of the addon or a screen of the panel's list", async () => {
    const { shell, say, answers, asked } = page();
    await say({ type: "navigate", id: 1, page: "help" }, { type: "navigate", id: 2, screen: "users" });
    expect(shell.go.mock.calls).toEqual([[{ page: "help" }], [{ screen: "users" }]]);
    expect(asked).toEqual([]);
    expect(answers).toEqual([
      { type: "navigate.result", id: 1, ok: true, accepted: true },
      { type: "navigate.result", id: 2, ok: true, accepted: true },
    ]);
  });

  it("does not lead to the page that is open: nothing is asked and nothing moves", async () => {
    const { gesture, shell, say, answers, asked } = page();
    gesture.now = "unsure";
    await say({ type: "navigate", id: 1, page: "settings" });
    expect(answers).toEqual([{ type: "navigate.result", id: 1, ok: true, accepted: true }]);
    expect(shell.go).not.toHaveBeenCalled();
    expect(asked).toEqual([]);
  });

  it("is nowhere else", async () => {
    const { shell, say, answers, asked } = page();
    const wrong = [{ page: "users" }, { page: "../users" }, { page: "" }, { page: "settings/../x" }, { screen: "settings" }, { screen: "/users?create=1" }, { screen: "users?create=1" }, { screen: "https://evil.example" }, { screen: "javascript:alert(1)" }, { to: "/users" }, {}];
    await say(...wrong.map((w, id) => ({ type: "navigate", id, ...w })));
    expect(answers.map((a) => a.ok)).toEqual(wrong.map(() => false));
    expect(answers[0]).toEqual(refused("navigate", 0, "target_denied"));
    expect(shell.go).not.toHaveBeenCalled();
    expect(asked).toEqual([]);
  });

  it("is asked of the admin when the click may have been the panel's own", async () => {
    const { gesture, shell, say, answers, asked } = page();
    gesture.now = "unsure";
    await say({ type: "navigate", id: 1, screen: "nodes" });
    expect(asked[0]!.question).toEqual({ kind: "go", target: { screen: "nodes" } });
    expect(shell.go).not.toHaveBeenCalled();
    asked[0]!.reply("declined");
    await settled();
    expect(shell.go).not.toHaveBeenCalled();
    await say({ type: "navigate", id: 2, screen: "nodes" });
    asked[1]!.reply("accepted");
    await settled();
    expect(shell.go).toHaveBeenCalledExactlyOnceWith({ screen: "nodes" });
    expect(answers.map((a) => a.accepted)).toEqual([false, true]);
  });
});

describe("a link", () => {
  const ask = async (url: string) => {
    const { say, answers, asked } = page();
    await say({ type: "open_external", id: 1, url });
    return asked[0]?.question ?? answers[0];
  };

  it("leads to a host of the manifest or to t.me, by https", async () => {
    expect(await ask("https://acme.dev/a?b=1#c")).toEqual({ kind: "open", url: "https://acme.dev/a?b=1#c", host: "acme.dev" });
    expect(await ask("HTTPS://T.ME/mikan")).toEqual({ kind: "open", url: "https://t.me/mikan", host: "t.me" });
    expect(await ask("https://acme.dev:8443/")).toEqual({ kind: "open", url: "https://acme.dev:8443/", host: "acme.dev:8443" });
    // What is shown is what opens: the parser has dropped the breaks and turned the slashes.
    expect(await ask("https:\\\\acme.dev\\\t\n@evil.example")).toEqual({ kind: "open", url: "https://acme.dev/@evil.example", host: "acme.dev" });
  });

  it("leads nowhere else", async () => {
    const wrong = [
      "http://acme.dev/", "https://evil.example/", "https://sub.acme.dev/", "https://acme.dev.evil.example/", "https://acme.dev./", "https://xacme.dev/",
      "https://acme.dev@evil.example/", "https://evil.example\\@acme.dev/", "https://user@acme.dev/", "https://:pass@acme.dev/", "https://user:pass@t.me/", "https://t.me:x/", "//acme.dev/", "/users", "acme.dev",
      "javascript:alert(1)//acme.dev", "data:text/html,acme.dev", "blob:https://acme.dev/1", "tg://resolve?domain=x", "happ://acme.dev/", "https://аcme.dev/", "https://", "https://[::1]/", "https://127.0.0.1/",
    ];
    for (const url of wrong) expect(await ask(url), url).toEqual(refused("open_external", 1, "link_host_denied"));
  });
});

describe("a file", () => {
  const ask = async (fields: object) => {
    const { say, answers, asked } = page();
    await say({ type: "download", id: 1, ...fields });
    return asked[0]?.question ?? answers[0];
  };

  it("is data of a type of the list under a name of that type", async () => {
    const file = async (fields: object) => {
      const asked = (await ask(fields)) as Question;
      return asked.kind === "download" ? [asked.name, asked.content.type, [...new Uint8Array(await asked.content.arrayBuffer())]] : asked;
    };
    expect(await file({ name: "rules.JSON", mime: "application/json", text: "{}" })).toEqual(["rules.JSON", "application/json;charset=utf-8", [0x7b, 0x7d]]);
    expect(await file({ name: "отчёт.csv", mime: "text/csv", text: "я" })).toEqual(["отчёт.csv", "text/csv;charset=utf-8", [0xd1, 0x8f]]);
    expect(await file({ name: "empty.txt", mime: "text/plain", text: "" })).toEqual(["empty.txt", "text/plain;charset=utf-8", []]);
    expect(await file({ name: "chart.png", mime: "image/png", bytes: PNG })).toEqual(["chart.png", "image/png", [...new Uint8Array(PNG)]]);
  });

  it("is nothing a browser or a system would run", async () => {
    const wrong = [
      { name: "a.html", mime: "text/html", text: "<script>" },
      { name: "a.svg", mime: "image/svg+xml", text: "<svg/>" },
      { name: "a.html", mime: "text/plain", text: "<script>" },
      { name: "a.txt.exe", mime: "text/plain", text: "MZ" },
      { name: "a.csv", mime: "text/plain", text: "x" },
      { name: "csv", mime: "text/csv", text: "x" },
      { name: "a.png", mime: "image/png", text: "x" },
      { name: "a.png", mime: "image/png", bytes: new TextEncoder().encode("<html>not a picture").buffer },
      { name: "a.png", mime: "image/png", bytes: new ArrayBuffer(3) },
      { name: "a.txt", mime: "text/plain", bytes: PNG },
      { name: "a.txt", mime: "TEXT/PLAIN", text: "x" },
      { name: "a.txt", mime: "text/plain;charset=x", text: "x" },
    ];
    for (const fields of wrong) expect(await ask(fields), JSON.stringify(fields)).toEqual(refused("download", 1, "bad_message"));
  });
});

describe("the address of a frame", () => {
  const at = (href: string) => new URL(href);

  it("is on the panel's own origin, out of the admin panel's path", () => {
    expect(frameSource("/_a/k/tool/abc/index.html", at("https://panel.example.com:2053/secret/addons/app/tool"))).toEqual({ url: "https://panel.example.com:2053/_a/k/tool/abc/index.html", own: true });
  });

  it("is on the addons' domain at the port the admin panel is open at", () => {
    const there = "https://addons.example.com/ui/tool/abc/index.html";
    expect(frameSource(there, at("https://panel.example.com/secret/"))).toEqual({ url: there, own: false });
    expect(frameSource(there, at("https://panel.example.com:8443/secret/"))).toEqual({ url: "https://addons.example.com:8443/ui/tool/abc/index.html", own: false });
    expect(frameSource("https://addons.example.com:2053/ui/x", at("https://panel.example.com:8443/")).url).toBe("https://addons.example.com:2053/ui/x");
  });
});

describe("the look of the panel", () => {
  it("comes again when the admin changes it", async () => {
    const { bridge, shell, answers } = page();
    shell.look.mockReturnValue({ lang: "en", theme: { ...theme, scheme: "light" } });
    bridge.update();
    await settled();
    expect(answers).toEqual([{ type: "update", lang: "en", theme: { ...theme, scheme: "light" } }]);
  });

  it("goes to no page without its bridge", () => {
    const p = panel();
    const bridge = openBridge(p.shell);
    bridge.update();
    expect(p.shell.look).not.toHaveBeenCalled();
    bridge.close();
  });
});
