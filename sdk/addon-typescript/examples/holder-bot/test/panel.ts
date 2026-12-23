import type { Addon } from "@getmikan/addon-sdk";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer, type IncomingHttpHeaders, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { TestContext } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { holder } from "../src/holder.ts";
import type { Message } from "../src/telegram.ts";

const TOKEN = "1:mbt_test";
const WAIT_MS = 10_000;
/** Of the stub, for a poll with nothing to give. */
const POLL_MS = 50;

type Json = Record<string, unknown>;

/** A request the stub got. Of the Bot API path is the method alone. */
export interface Call {
  path: string;
  headers: IncomingHttpHeaders;
  body: Json;
}

export interface Given {
  scopes?: string[];
  /** The answers of the operations by "METHOD path". */
  answers?: Record<string, unknown>;
  /** The refusal of the first call of a method of the Bot API. */
  refuse?: Record<string, { error_code: number; description: string }>;
}

/** A stub with what the example asks of the real panel. The addon runs against it until the test ends. */
export class Panel {
  readonly calls: Call[] = [];
  readonly strays: string[] = [];
  readonly #given: Given;
  readonly #queue = new Map<string, unknown[]>();

  constructor(given: Given) {
    this.#given = given;
  }

  static async start(t: TestContext, given: Given = {}): Promise<Panel> {
    const panel = new Panel(given);
    const server = createServer((request, response) => {
      const chunks: Buffer[] = [];
      request.on("data", (chunk: Buffer) => chunks.push(chunk));
      request.on("end", () => {
        const text = Buffer.concat(chunks).toString();
        void panel.#answer({ path: `${request.method} ${new URL(request.url ?? "", "http://panel").pathname}`, headers: request.headers, body: text ? (JSON.parse(text) as Json) : {} }, response);
      });
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = `127.0.0.1:${(server.address() as AddressInfo).port}`;
    const dir = await mkdtemp(join(tmpdir(), "holder-"));
    await writeFile(join(dir, "bootstrap"), "mab_test");
    await writeFile(join(dir, "bot_token"), TOKEN);
    delete process.env["MIKAN_BOT_TOKEN_FILE"];
    process.env["MIKAN_BOT_API"] = address;
    const quiet = { debug: () => undefined, info: () => undefined, warn: () => undefined, error: () => undefined };
    const addon: Addon<never> = holder({ panel: address, bootstrapFile: join(dir, "bootstrap"), logger: quiet }) as Addon<never>;
    const done = addon.run();
    t.after(async () => {
      // As the admin stops an addon: outside of a container it exits.
      panel.give("control", { id: "stop", lease: "l_stop", kind: "stop", deadline_ms: 10_000, body: { reason: "admin" } });
      const code = await done;
      server.closeAllConnections();
      server.close();
      await rm(dir, { recursive: true });
      if (code !== 0 || panel.strays.length > 0) throw new Error(`the addon exits with ${code}, and calls ${panel.strays.join(", ")}`);
    });
    return panel;
  }

  /** Puts an item into a lane, or an update into the lane bot. */
  give(lane: string, item: Json): void {
    this.#queue.set(lane, [...(this.#queue.get(lane) ?? []), { lane, ...item }]);
  }

  /** The calls of path, once there are n. */
  async wait(path: string, n: number): Promise<Call[]> {
    for (const until = Date.now() + WAIT_MS; Date.now() < until; await sleep(2)) {
      const found = this.calls.filter((call) => call.path === path);
      if (found.length >= n) return found;
    }
    throw new Error(`no ${n} calls of ${path}: ${JSON.stringify(this.calls.map((call) => [call.path, call.body]))}`);
  }

  /** The first n messages the bot sends. */
  async sent(n: number): Promise<Message[]> {
    return (await this.wait("sendMessage", n)).map(({ body }) => body as unknown as Message);
  }

  async #answer(call: Call, response: ServerResponse): Promise<void> {
    const reply = (status: number, body: unknown): void => void response.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(body));
    const { scopes = ["bot:holder", "bot:notices", "bot:chats", "accounts:read", "billing:invoice"], answers = {}, refuse = {} } = this.#given;
    const { path } = call;
    const ofBot = `POST /bot${TOKEN}/`;
    if (path.startsWith(ofBot)) {
      const method = path.slice(ofBot.length);
      this.calls.push({ ...call, path: method });
      if (method === "getUpdates") return reply(200, { ok: true, result: await this.#take("bot") });
      const refusal = refuse[method];
      delete refuse[method];
      return refusal ? reply(refusal.error_code, { ok: false, ...refusal }) : reply(200, { ok: true, result: { message_id: 1 } });
    }
    this.calls.push(call);
    if (path === "POST /api/v1/addon/session") {
      return reply(200, {
        token: "mat_test",
        expires_in: 900,
        addon_api: "3.0",
        features: [],
        addon: { iid: "holder-bot", ref: "example/holder-bot", version: "0.1.0", epoch: 1 },
        grant: { rev: 1, state: "active", scopes: scopes.map((scope) => ({ scope })), denied_optional: [], inactive: [] },
        limits: { rps: 200, mutations: 5 },
        inbox: { lanes: ["control", "events"], max_wait_ms: 25_000 },
      });
    }
    if (path === "POST /api/v1/addon/inbox/poll") return reply(200, { items: await this.#take((call.body["lanes"] as string[])[0] ?? "") });
    if (answers[path] !== undefined) return reply(200, answers[path]);
    if (path === "GET /api/v1/addon/settings") return reply(200, { values: {}, secrets: {} });
    if (path.startsWith("POST /api/v1/addon/")) return reply(200, {}); // ack, an answer to an item, the status
    this.strays.push(path);
    reply(404, { detail: "not_found" });
  }

  /** What is in a lane, after a while when it is empty. */
  async #take(lane: string): Promise<unknown[]> {
    for (const until = Date.now() + POLL_MS; Date.now() < until && !this.#queue.has(lane); ) await sleep(2);
    const items = this.#queue.get(lane) ?? [];
    this.#queue.delete(lane);
    return items;
  }
}

/** The buttons of a message by their text, each as its callback_data, url or copy_text. */
export const buttonsOf = (message: Message | undefined): Record<string, string | undefined> =>
  Object.fromEntries((message?.reply_markup?.inline_keyboard ?? []).flat().map((button) => [button.text, button.callback_data ?? button.url ?? button.copy_text?.text]));
