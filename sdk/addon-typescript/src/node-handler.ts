import { randomBytes } from "node:crypto";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, request as httpRequest, type IncomingMessage, type RequestListener, type Server } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import type { Ctx } from "./context.ts";
import { responseOf } from "./http.ts";
import type { PageHandler } from "./page-rpc.ts";

/** Carries the id of a call through the socket. The application does not see it. */
const CALL_HEADER = "mikan-call";

/** The contexts of the requests the applications have. */
const contexts = new WeakMap<IncomingMessage, Ctx>();

/**
 * The context of the call nodeHandler serves by request, such as that of a route of Express:
 *
 *     app.get("/orders", async (req, res) => {
 *       const ctx = fromRequest(req);
 *
 * undefined for a request that is no call of a page. S is the form of the settings.
 */
export function fromRequest<S extends object = Record<string, unknown>>(request: IncomingMessage): Ctx<S> | undefined {
  return contexts.get(request) as unknown as Ctx<S> | undefined;
}

/**
 * A handler of the pages' calls out of a handler of node:http, such as an Express application:
 *
 *     pageRpc: nodeHandler(app)
 *
 * A route gets the context of the call by fromRequest. app gets the calls through a unix socket in a
 * folder of its own that no other user may enter: on a port of the loopback any process of the
 * server could call the page of the admin.
 */
export function nodeHandler<S extends object = Record<string, unknown>>(app: RequestListener): PageHandler<S> {
  let listening: Promise<string> | undefined;
  const calls = new Map<string, Ctx>();
  const serve: RequestListener = (request, response) => {
    const ctx = calls.get(takeCallId(request));
    if (ctx !== undefined) contexts.set(request, ctx);
    return app(request, response);
  };
  return async (request, ctx) => {
    listening ??= listen(createServer(serve));
    const id = randomBytes(16).toString("hex");
    calls.set(id, ctx as unknown as Ctx);
    try {
      return await exchange(await listening, request, id);
    } finally {
      calls.delete(id);
    }
  };
}

/** Takes the id of its call out of request. */
function takeCallId(request: IncomingMessage): string {
  // Node makes both of rawHeaders when they are first asked for, so that goes last.
  const { headers, headersDistinct, rawHeaders } = request;
  const id = String(headers[CALL_HEADER] ?? "");
  delete headers[CALL_HEADER];
  delete headersDistinct[CALL_HEADER];
  const at = rawHeaders.findIndex((name, i) => i % 2 === 0 && name.toLowerCase() === CALL_HEADER);
  if (at >= 0) rawHeaders.splice(at, 2);
  return id;
}

/** Has server listen where nobody else may call it, and gives the place. It keeps no process up. */
function listen(server: Server): Promise<string> {
  let path: string;
  if (process.platform === "win32") {
    // No unix sockets in Node there: a pipe with a name nobody can guess, for an addon in the making.
    path = `\\\\.\\pipe\\mikan-addon-${randomBytes(16).toString("hex")}`;
  } else {
    const dir = mkdtempSync(join(tmpdir(), "mikan-addon-")); // 0700
    process.once("exit", () => rmSync(dir, { recursive: true, force: true }));
    path = join(dir, "pages.sock");
  }
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(path, () => resolve(path)).unref();
  });
}

function exchange(socketPath: string, request: Request, id: string): Promise<Response> {
  const { pathname, search } = new URL(request.url);
  const headers = { ...Object.fromEntries(request.headers), host: "addon.invalid", [CALL_HEADER]: id };
  return new Promise((resolve, reject) => {
    const sent = httpRequest({ socketPath, method: request.method, path: pathname + search, headers, signal: request.signal, agent: false }, (answer) => {
      resolve(answerOf(answer));
    });
    sent.on("error", reject); // it may come once more, after the answer
    if (request.body === null) sent.end();
    else Readable.fromWeb(request.body as Parameters<typeof Readable.fromWeb>[0]).on("error", reject).pipe(sent);
  });
}

function answerOf(answer: IncomingMessage): Response {
  const headers = new Headers();
  for (const [name, values] of Object.entries(answer.headersDistinct)) {
    for (const value of values ?? []) headers.append(name, value);
  }
  const body = Readable.toWeb(answer) as ReadableStream<Uint8Array>;
  const response = responseOf(answer.statusCode!, headers, body);
  if (response.body === null) void body.cancel();
  return response;
}
