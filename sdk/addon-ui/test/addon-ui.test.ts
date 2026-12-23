// The built files against a stand-in of the panel over a real MessageChannel.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { describe, it, mock, type TestContext } from "node:test";
import { connected, INIT, openPage, PanelEnd, type Refused } from "./panel.ts";

/** A connected page whose port closes with the test. */
async function opened(t: TestContext, init?: object) {
  const page = await connected(init);
  t.after(() => page.end.close());
  return page;
}

/** What has been sent by now has come: a message through a channel of its own is behind it. */
const settled = () => new Promise((resolve) => setTimeout(resolve, 20));

describe("connect", () => {
  it("takes the port only from the first init of the window around", async (t) => {
    const page = await openPage();
    const [stranger, panel, late] = [new PanelEnd(), new PanelEnd(), new PanelEnd()];
    t.after(() => [stranger, panel, late].forEach((end) => end.close()));
    page.post(INIT, { source: {}, ports: [stranger.port] });
    page.post(INIT, { source: page.window, ports: [stranger.port] });
    page.post(INIT);
    page.post(INIT, { ports: [stranger.port, late.port] });
    page.post({ type: "hello" }, { ports: [stranger.port] });
    page.post(INIT, { ports: [panel.port] });
    page.post({ ...INIT, page: "other" }, { ports: [late.port] });
    const connectedTo = await page.connect();
    assert.equal(connectedTo.page, "main");
    connectedTo.toast("hello");
    assert.deepEqual(await panel.heard(1), [{ type: "toast", text: "hello", kind: "ok" }]);
    await settled();
    assert.deepEqual([...stranger.sent, ...late.sent], []);
  });

  it("refuses a page open by itself, a panel of another version, and one that is silent", async (t) => {
    const alone = await openPage();
    alone.window.parent = alone.window;
    await assert.rejects(alone.connect(), { name: "PanelError", code: "network", status: 0 });

    const other = await openPage();
    const end = new PanelEnd();
    t.after(() => end.close());
    other.post({ ...INIT, bridge: 4 }, { ports: [end.port] });
    await assert.rejects(other.connect(), { name: "PanelError", code: "unsupported" });

    const silent = await openPage();
    t.mock.timers.enable({ apis: ["setTimeout"] });
    const connecting = silent.connect();
    silent.window.dispatchEvent(new Event("load"));
    t.mock.timers.tick(10_000);
    await assert.rejects(connecting, { name: "PanelError", code: "network" });
  });

  it("passes over what it does not know in init", async (t) => {
    const theme = { scheme: "dark", tokens: { bg: "#000", surface_soft: "#111", glow: "red", text: 7 }, contrast: "high" };
    const { panel, root, styles } = await opened(t, { theme, caps: ["rpc", "later", 7], more: {} });
    assert.deepEqual(panel.caps, ["rpc", "later"]);
    assert.deepEqual(panel.theme, { scheme: "dark", tokens: { bg: "#000", surface_soft: "#111" } });
    assert.deepEqual([...styles], [["--mikan-bg", "#000"], ["--mikan-surface-soft", "#111"]]);
    assert.deepEqual([root.lang, root.style.colorScheme, panel.role], ["en", "dark", "owner"]);
  });
});

describe("the look", () => {
  it("follows the panel's update, and tells of what has changed", async (t) => {
    const { end, panel, root, styles } = await opened(t);
    const [onTheme, onLang, off] = [mock.fn(), mock.fn(), mock.fn()];
    panel.on("theme", onTheme);
    panel.on("lang", onLang);
    panel.on("lang", off)();
    end.say({ type: "update", lang: "ru", theme: INIT.theme });
    end.say({ type: "update", lang: "ru", theme: { scheme: "light", tokens: { bg: "#fff" } } });
    await settled();
    assert.deepEqual([onLang.mock.calls.map((c) => c.arguments), off.mock.callCount()], [[["ru"]], 0]);
    assert.deepEqual(onTheme.mock.calls.map((c) => c.arguments), [[{ scheme: "light", tokens: { bg: "#fff" } }]]);
    assert.deepEqual([[...styles], root.style.colorScheme, root.lang, panel.lang], [[["--mikan-bg", "#fff"]], "light", "ru", "ru"]);
  });
});

describe("call", () => {
  it("gives the result of its own answer and passes over any other", async (t) => {
    const { end, panel } = await opened(t);
    const calling = panel.call("rules.list", { page: 1, skipped: undefined, at: new Date(0) });
    const [sent] = await end.heard(1);
    assert.deepEqual(sent, { type: "rpc", id: 1, method: "rules.list", params: { page: 1, at: "1970-01-01T00:00:00.000Z" }, deadline_ms: 10_000 });
    end.answer({ ...sent!, id: 99 }, { ok: true, result: "of no call" });
    end.answer({ ...sent!, type: "copy" }, { ok: true, result: "of another type" });
    end.say([]);
    end.answer(sent!, { ok: true, result: { rules: [] } });
    assert.deepEqual(await calling, { rules: [] });
  });

  it("rejects with the error of the panel or of the addon", async (t) => {
    const { end, panel } = await opened(t);
    const cases = [
      { error: { code: "addon_unavailable", retry: true, status: 503, retry_after_s: 5 }, want: { code: "addon_unavailable", retry: true, status: 503, retryAfterS: 5 } },
      { error: { code: "rule_taken", retry: false }, want: { code: "rule_taken", retry: false, status: undefined, retryAfterS: undefined } },
      { error: "odd", want: { code: "failed", retry: false, status: undefined, retryAfterS: undefined } },
    ];
    for (const [i, { error, want }] of cases.entries()) {
      const calling = panel.call("x");
      end.answer((await end.heard(i + 1))[i]!, { ok: false, error });
      await assert.rejects(calling, { name: "PanelError", ...want });
    }
    const loop: Record<string, unknown> = {};
    loop.self = loop;
    await assert.rejects(panel.call("x", loop), { code: "bad_message", status: 400 });
  });

  it("ends without an answer in time", async (t) => {
    const { panel } = await opened(t);
    t.mock.timers.enable({ apis: ["setTimeout"] });
    const calling = panel.call("slow", undefined, { deadlineMs: 300 });
    t.mock.timers.tick(5300);
    await assert.rejects(calling, { code: "network", status: 0, retry: true });
  });

  it("holds the ninth call until one of the eight is answered", async (t) => {
    const { end, panel } = await opened(t);
    const calls = Array.from({ length: 9 }, (_, i) => panel.call(`m${i}`));
    await end.heard(8);
    await settled();
    assert.equal(end.sent.length, 8);
    end.answer(end.sent[3]!, { ok: false, error: { code: "no", retry: false } });
    await assert.rejects(calls[3]!, { code: "no" });
    assert.equal((await end.heard(9))[8]!.method, "m8");
    for (const sent of end.sent) end.answer(sent, { ok: true, result: null });
    await Promise.allSettled(calls);
  });

  it("does not talk so much that the panel closes the page", async (t) => {
    const { end, panel } = await opened(t);
    const answering = (async () => {
      for (let i = 0; i < 160; i += 1) end.answer((await end.heard(i + 1))[i]!, { ok: true });
    })();
    const calls = Array.from({ length: 160 }, () => panel.call("m"));
    await end.heard(150);
    await settled();
    assert.equal(end.sent.length, 150);
    await Promise.all([answering, ...calls]);
  });

  it("sends a request to the addon's routes", async (t) => {
    const { end, panel } = await opened(t);
    const calling = [panel.fetch("/rules?page=1"), panel.fetch("/rules", { body: { on: true }, deadlineMs: 500 }), panel.fetch("/rules/1", { method: "DELETE" })];
    const sent = await end.heard(3);
    assert.deepEqual(sent.map(({ method, params, deadline_ms }) => ({ method, params, deadline_ms })), [
      { method: "http", params: { method: "GET", path: "/rules?page=1" }, deadline_ms: 10_000 },
      { method: "http", params: { method: "POST", path: "/rules", body: { on: true } }, deadline_ms: 500 },
      { method: "http", params: { method: "DELETE", path: "/rules/1" }, deadline_ms: 10_000 },
    ]);
    for (const [i, message] of sent.entries()) end.answer(message, { ok: true, result: i });
    assert.deepEqual(await Promise.all(calling), [0, 1, 2]);
  });
});

describe("what the panel does for the page", () => {
  it("sends each request with its fields, and says whether the admin agreed", async (t) => {
    const { end, panel } = await opened(t);
    const png = new Uint8Array([0, 1, 2, 3]).subarray(1, 3);
    const cases = [
      { ask: () => panel.confirm("Delete?", { danger: true }), want: { type: "confirm", text: "Delete?", title: undefined, action: undefined, danger: true } },
      { ask: () => panel.navigate({ screen: "users" }), want: { type: "navigate", screen: "users" } },
      { ask: () => panel.copy("text"), want: { type: "copy", text: "text" } },
      { ask: () => panel.download("Rules.CSV", "a;b"), want: { type: "download", name: "Rules.CSV", mime: "text/csv", text: "a;b" } },
      { ask: () => panel.download("qr.png", png), want: { type: "download", name: "qr.png", mime: "image/png", bytes: new Uint8Array([1, 2]).buffer } },
      { ask: () => panel.openExternal(new URL("https://t.me/x")), want: { type: "open_external", url: "https://t.me/x" } },
    ];
    for (const [i, { ask, want }] of cases.entries()) {
      const accepted = i % 2 === 0;
      const asking = ask();
      const message = (await end.heard(i + 1))[i]!;
      assert.deepEqual(message, { id: i + 1, ...want });
      end.answer(message, { ok: true, accepted });
      assert.equal(await asking, accepted);
    }
    await assert.rejects(panel.download("setup.exe", ""), { code: "bad_message" });
  });

  it("rejects with the panel's refusal of an act without a click", async (t) => {
    const { end, panel } = await opened(t);
    const copying = panel.copy("text");
    end.answer((await end.heard(1))[0]!, { ok: false, error: { code: "no_gesture", status: 403, retry: false } });
    await assert.rejects(copying, (e: Refused) => e.name === "PanelError" && e.code === "no_gesture" && e.status === 403);
  });

  it("keeps a toast and a height within the bridge's bounds", async (t) => {
    const { end, panel } = await opened(t);
    panel.toast("");
    panel.toast(`${"x".repeat(198)}\u{1F34A}\u{1F34A}`, "error");
    for (const height of [120.2, 121, Number.NaN, 0, 1e9]) panel.resize(height);
    await settled();
    assert.deepEqual(end.sent, [
      { type: "toast", text: `${"x".repeat(198)}…`, kind: "error" },
      { type: "resize", height: 121 },
      { type: "resize", height: 1 },
      { type: "resize", height: 10_000 },
    ]);
  });
});

describe("the built files", () => {
  it("keep to the policy a page is served with: no eval, no markup of their own, no requests", async () => {
    const script = await readFile(new URL("../dist/addon-ui.js", import.meta.url), "utf8");
    const style = await readFile(new URL("../dist/addon-ui.css", import.meta.url), "utf8");
    assert.doesNotMatch(script, /\beval\b|new Function|innerHTML|createElement|XMLHttpRequest|WebSocket|sendBeacon|(?<!\.)\bimport\b|(?<![.\w#])fetch\(\s*["'`]/);
    assert.doesNotMatch(style, /@import|url\(/);
  });

  it("are those mikan-addon init puts into a new project", async () => {
    for (const name of ["addon-ui.js", "addon-ui.css"]) {
      const built = await readFile(new URL(`../dist/${name}`, import.meta.url), "utf8");
      const template = await readFile(new URL(`../../addon-go/internal/cli/templates/ui/ui/${name}`, import.meta.url), "utf8");
      assert.equal(template, built, `copy dist/${name} into sdk/addon-go/internal/cli/templates/ui/ui`);
    }
  });
});
