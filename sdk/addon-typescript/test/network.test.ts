import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type RequestListener, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, type TestContext } from "node:test";
import manifest from "../../../testdata/addons-v3/manifests/valid/referrals.json" with { type: "json" };
import { App } from "../src/addon.ts";
import { useProxy } from "../src/egress.ts";
import { panelNetwork, readUpTo, send } from "../src/http.ts";
import { Limiter } from "../src/limiter.ts";
import { stderrLogger } from "../src/log.ts";
import { Secret } from "../src/secret.ts";
import { Scope } from "../src/time.ts";

const { ui: _pages, ...contributes } = manifest.contributes;
const PROXIES = ["HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"];
const MIB = 1024 * 1024;

async function listening(t: TestContext, listener: RequestListener): Promise<{ server: Server; address: string }> {
  const server = createServer(listener);
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => void server.close().closeAllConnections());
  return { server, address: `127.0.0.1:${(server.address() as AddressInfo).port}` };
}

const ask = (address: string, path: string, timeoutMs = 10_000): Promise<unknown> =>
  send(panelNetwork(address), new Scope([]), { op: "op", method: "GET", path, timeoutMs }, "Bearer", new Secret("mat_test_1"));

test("a flood of the protocol's calls stops no call of the author's", async () => {
  const limiter = new Limiter();
  const limits = { rps: 10, mutations: 0 };
  const over = new AbortController();
  const flood = Array.from({ length: 60 }, () => limiter.wait(over.signal, limits, true, false).catch(() => undefined));
  await limiter.wait(AbortSignal.timeout(3000), limits, false, false);
  over.abort();
  await Promise.all(flood);
});

test("a call that is over takes no room of another", async () => {
  const limiter = new Limiter();
  const limits = { rps: 1, mutations: 0 };
  await assert.rejects(limiter.wait(AbortSignal.abort(new Error("over")), limits, false, false), /over/);
  await limiter.wait(AbortSignal.timeout(100), limits, false, false);
});

test("a body that has stalled ends with the signal", async (t) => {
  // The timer of AbortSignal.timeout keeps no process awake, and nothing else here does.
  const awake = setInterval(() => undefined, 1000);
  t.after(() => clearInterval(awake));
  const stalled = new ReadableStream<Uint8Array>({ start: (to) => to.enqueue(new Uint8Array(3)), cancel: () => new Promise(() => undefined) });
  await assert.rejects(readUpTo(stalled, 10, AbortSignal.timeout(20)), { name: "TimeoutError" });
  assert.equal((await readUpTo(new Response("abc").body, 3))?.byteLength, 3);
  assert.equal(await readUpTo(new Response("abcd").body, 3), undefined);
});

test("an answer is whole or an error that does not name the panel", async (t) => {
  const { address } = await listening(t, (request, response) => {
    switch (request.url) {
      case "/base/large":
        return void response.end(Buffer.alloc(16 * MIB + 1));
      case "/base/whole":
        return void response.end(Buffer.alloc(16 * MIB));
      case "/base/cut":
        response.writeHead(200, { "content-length": "10" }).write("{");
        return void setTimeout(() => response.destroy(), 20);
      case "/base/elsewhere":
        return void response.writeHead(307, { location: "/base/whole" }).end();
      default: // never
    }
  });
  const base = `http://${address}/base/`;
  assert.equal(((await ask(base, "/whole")) as { body: Uint8Array }).body.byteLength, 16 * MIB);
  await assert.rejects(ask(base, "/large"), /over 16 MiB/);
  await assert.rejects(ask(base, "/elsewhere"), { name: "ApiError", status: 307 });
  await assert.rejects(ask(base, "/never", 100), { name: "NoAnswerError", message: /timeout/, unsent: false });
  await assert.rejects(ask(base, "/cut"), (err: Error) => err.name === "NoAnswerError" && !err.message.includes("127.0.0.1"));
  await assert.rejects(ask("127.0.0.1:1", "/"), { name: "NoAnswerError", message: "no answer of the panel: ECONNREFUSED", unsent: true });
  assert.throws(() => panelNetwork("ftp://sekret"), (err: Error) => /MIKAN_API/.test(err.message) && !err.message.includes("sekret"));
});

/** Sets the proxy of the environment for a test, and gives the environment back after it. */
function setProxy(t: TestContext, proxy: string | undefined): void {
  const before = PROXIES.map((name) => [name, process.env[name]] as const);
  for (const name of PROXIES) delete process.env[name];
  if (proxy) process.env["HTTPS_PROXY"] = proxy;
  t.after(() => {
    for (const [name, value] of before) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
}

test("the global fetch goes through the proxy, and the calls of the panel do not", async (t) => {
  const asked: string[] = [];
  const panel = await listening(t, (request, response) => {
    asked.push(request.url!);
    const session = { token: "mat_test_1", expires_in: 900, addon_api: "3.0", grant: { rev: 1, scopes: [] }, inbox: { lanes: [] }, limits: {} };
    const settings = { values: { bonus_days: 7 }, secrets: {} };
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify(request.url === "/api/v1/addon/session" ? session : settings));
  });
  const proxied: string[] = [];
  const proxy = await listening(t, (request, response) => {
    proxied.push(`${request.method} ${request.url}`);
    response.writeHead(500).end();
  });
  proxy.server.on("connect", (request, socket) => {
    proxied.push(`CONNECT ${request.url}`);
    socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
  });
  setProxy(t, `http://${proxy.address}`);
  const dir = mkdtempSync(join(tmpdir(), "mikan-sdk-test-"));
  t.after(() => rmSync(dir, { recursive: true }));
  writeFileSync(join(dir, "bootstrap"), "mab_test_1\n");
  const stop = new AbortController();
  let days: number | undefined;
  const once = async (ctx: { settings: { bonus_days?: number } }): Promise<void> => {
    days = ctx.settings.bonus_days;
    await assert.rejects(fetch("https://api.acme.dev/v1/report"));
    stop.abort();
  };
  const app = new App<{ bonus_days: number }>({ ...manifest, contributes }, { background: { once } }, { panel: panel.address, bootstrapFile: join(dir, "bootstrap") });
  await app.work(stop.signal);
  assert.equal(days, 7);
  assert.deepEqual(proxied, ["CONNECT api.acme.dev:443"]);
  assert.ok(asked.includes("/api/v1/addon/session") && asked.includes("/api/v1/addon/settings"));
});

test("a container without the proxy is warned of", (t) => {
  setProxy(t, undefined);
  const warnings: string[] = [];
  const log = { ...stderrLogger(), warn: (message: string) => void warnings.push(message) };
  const { egress: _egress, ...closed } = manifest;
  useProxy(manifest, false, log);
  useProxy(closed, true, log);
  assert.deepEqual(warnings, []);
  useProxy(manifest, true, log);
  assert.match(warnings.join(), /^HTTPS_PROXY is not set/);
});
