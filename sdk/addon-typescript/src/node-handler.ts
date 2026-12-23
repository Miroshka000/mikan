import { randomBytes } from "node:crypto";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, request as httpRequest, type IncomingMessage, type RequestListener, type Server } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import { BODILESS } from "./secrets.ts";

/**
 * A handler of the pages' calls out of a handler of node:http, such as an Express application:
 *
 *     pageRpc: nodeHandler(app)
 *
 * app gets the calls through a unix socket in a folder of its own that no other user may enter: on
 * a port of the loopback any process of the server could call the page of the admin.
 */
export function nodeHandler(app: RequestListener): (request: Request) => Promise<Response> {
  let listening: Promise<string> | undefined;
  return async (request) => {
    listening ??= listen(createServer(app));
    return exchange(await listening, request);
  };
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

function exchange(socketPath: string, request: Request): Promise<Response> {
  const { pathname, search } = new URL(request.url);
  const headers = { ...Object.fromEntries(request.headers), host: "addon.invalid" };
  return new Promise((resolve, reject) => {
    const sent = httpRequest({ socketPath, method: request.method, path: pathname + search, headers, signal: request.signal, agent: false }, (answer) => {
      resolve(responseOf(answer));
    });
    sent.on("error", reject); // it may come once more, after the answer
    if (request.body === null) sent.end();
    else Readable.fromWeb(request.body as Parameters<typeof Readable.fromWeb>[0]).on("error", reject).pipe(sent);
  });
}

function responseOf(answer: IncomingMessage): Response {
  const headers = new Headers();
  for (const [name, values] of Object.entries(answer.headersDistinct)) {
    for (const value of values ?? []) headers.append(name, value);
  }
  const status = answer.statusCode!;
  if (BODILESS.has(status)) {
    answer.resume();
    return new Response(null, { status, headers });
  }
  return new Response(Readable.toWeb(answer) as ReadableStream<Uint8Array>, { status, headers });
}
