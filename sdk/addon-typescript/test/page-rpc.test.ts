import assert from "node:assert/strict";
import type { IncomingMessage, ServerResponse } from "node:http";
import type { Ctx } from "../src/context.ts";
import { test } from "node:test";
import { Failure } from "../src/error.ts";
import { ANSWER_BODY_MAX } from "../src/gen/contract.ts";
import { fromRequest, nodeHandler } from "../src/node-handler.ts";
import { isSafePath, requestOf, resultOf } from "../src/page-rpc.ts";

const CTX = { page: "stats", caller: { admin_ref: "adm_X", role: "owner", lang: "ru" } };

const refused = (reason: RegExp) => (err: unknown) => err instanceof Failure && err.code === "bad_request" && !err.retry && reason.test(String(err.cause));

/** The signal of a handler that has time left. */
const going = new AbortController().signal;

test("the paths a page may ask for", () => {
  const denied = [
    ...["", "users", "/mikan/v3/event", "//mikan/v3/event", "/x/../mikan/v3/event", "/./mikan/v3/event", "/%6dikan/v3/event", "/MIKAN/v3/event"],
    ...["/mikan", "/mikan?x=1", "/%20mikan/v3/event", "/..%2fmikan", "/%2e%2e/mikan", "/x%5c..", "/x%252e", "/x\\..\\mikan", "/a\nb", "/a%0ab", "/a%00"],
    ...["/mikan;v=1/v3/event", "/;/mikan/v3/event", "/x/..;/mikan/v3/event", "/x/..%3b/mikan", "/mikan%3bx/v3/event", "/%3B/mikan", "/a;v=1/b"],
    ...["/a b", "/имя", "/a#b", "/%zz", "http://panel/x", `/${"a".repeat(1024)}`],
  ];
  assert.deepEqual(denied.filter(isSafePath), []);
  const allowed = ["/", "/api/orders?from=1;2&q=a%20b", "/a/%D0%B8", "/mikan-stats", "/x/mikan/", `/${"a".repeat(1023)}`];
  assert.deepEqual(allowed.filter(isSafePath), allowed);
});

test("the request of a call", async () => {
  const request = requestOf({ ctx: CTX, body: { method: "orders.list", params: { page: 2, "Mikan-Role": "support" } } });
  assert.deepEqual([request.method, new URL(request.url).pathname, await request.json()], ["POST", "/orders.list", { page: 2, "Mikan-Role": "support" }]);
  assert.deepEqual(Object.fromEntries(request.headers), {
    "mikan-page": "stats",
    "mikan-admin-ref": "adm_X",
    "mikan-role": "owner",
    "accept-language": "ru",
    "content-type": "application/json",
  });
  const http = (params: unknown): object => ({ method: "http", params });
  for (const [body, reason] of [
    [{ method: ".." }, /the path/],
    [{ method: "a/b" }, /a method with its params/],
    [http({ method: "CONNECT", path: "/" }), /the HTTP method/],
    [http({ method: "get", path: "/" }), /the HTTP method/],
    [http(undefined), /the HTTP method/],
    [http({ method: "GET", path: "/", body: {} }), /has no body/],
  ] as const) {
    assert.throws(() => requestOf({ ctx: CTX, body: body as Record<string, unknown> }), refused(reason));
  }
});

test("an answer over the limit is an error", async () => {
  const endless = new ReadableStream({ pull: (c) => c.enqueue(new Uint8Array(ANSWER_BODY_MAX / 4)) });
  await assert.rejects(resultOf(new Response(endless), going), { code: "result_too_large" });
  await assert.rejects(resultOf(new Response(new Uint8Array([0xff])), going), { code: "bad_result" });
});

test("nodeHandler hands the call to an application of node:http", async () => {
  const seen: unknown[] = [];
  const handler = nodeHandler((request: IncomingMessage, response: ServerResponse) => {
    seen.push(fromRequest(request));
    assert.doesNotMatch(JSON.stringify([request.headers, request.headersDistinct, request.rawHeaders]), /mikan-call/i);
    if (request.url === "/unusual") return void response.writeHead(999).end();
    if (request.url === "/nothing") return void response.writeHead(204).end();
    if (request.url === "/never") return;
    let body = "";
    request.on("data", (chunk) => (body += String(chunk)));
    request.on("end", () => {
      response.writeHead(201, { "content-type": "application/json" });
      response.end(JSON.stringify({ method: request.method, url: request.url, role: request.headers["mikan-role"], body }));
    });
  });
  const post = requestOf({ ctx: CTX, body: { method: "http", params: { method: "POST", path: "/orders?day=1", body: { n: 1 } } } });
  const [ctx, other] = [{}, {}] as [Ctx, Ctx];
  const answer = await handler(post, ctx);
  assert.equal(answer.status, 201);
  assert.deepEqual(await answer.json(), { method: "POST", url: "/orders?day=1", role: "owner", body: '{"n":1}' });
  const get = (path: string, signal?: AbortSignal): Request => requestOf({ ctx: CTX, body: { method: "http", params: { method: "GET", path } } }, signal);
  assert.equal((await handler(get("/nothing"), other)).status, 204);
  assert.deepEqual([seen[0] === ctx, seen[1] === other], [true, true]);
  await assert.rejects(resultOf(await handler(get("/unusual"), ctx), going), { code: "http_999" });
  await assert.rejects(async () => handler(get("/never", AbortSignal.timeout(50)), ctx));
});
