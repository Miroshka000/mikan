// An addon of the browser test: its manifest and the bundle of its pages, and the process on the
// panel's server that uploads the bundle and answers what the pages call.
//
//   node addon.mjs NAME    prints the manifest, for the admin to approve
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { stripTypeScriptTypes } from "node:module";
import { fileURLToPath } from "node:url";

const at = (path) => new URL(path, import.meta.url);
const VERSION = "1.0.0";
const POLL_WAIT_MS = 20_000;

/** good is written with @getmikan/addon-ui; the rest speak to the bridge by themselves, past the SDK's manners. */
export const ADDONS = {
  good: { title: "Good page" },
  // It changes something, so an operator who may only look must not open it.
  thief: { title: "Thief page", permissions: [{ scope: "users:write", objects: "own", limits: { changes_per_day: 1 }, why: { en: "To be wider than a look" } }] },
  navigator: { title: "Navigator page" },
  flooder: { title: "Flooder page" },
};

/** The archive of the pages, the same bytes each time, and the manifest that names it. */
export function pack(name) {
  const archive = tar({ ...filesOf(`bundles/${name}/`), ...(name === "good" ? addonUI() : { "bridge.js": readFileSync(at("bundles/bridge.js")) }) });
  const { title, permissions } = ADDONS[name];
  const manifest = {
    manifest: 3, ref: `local/${name}`, version: VERSION, name: { en: title }, description: { en: "An addon of the browser test" },
    engines: { "addon-api": ">=3.0 <4" }, runtime: { type: "external" }, ...(permissions && { permissions }),
    contributes: { ui: { bundle: `sha256:${createHash("sha256").update(archive).digest("hex")}`, pages: [{ id: "main", title: { en: title }, nav: true }] } },
  };
  return { archive, manifest: JSON.stringify(manifest) };
}

function filesOf(dir) {
  return Object.fromEntries(readdirSync(at(dir)).map((file) => [file, readFileSync(at(dir + file))]));
}

/** The modules of @getmikan/addon-ui as they are in the repository, without their types: no bundler is needed. */
function addonUI() {
  const src = "../../sdk/addon-ui/src/";
  const modules = readdirSync(at(src), { recursive: true }).map((file) => file.replaceAll("\\", "/")).filter((file) => file.endsWith(".ts"));
  return Object.fromEntries(modules.map((file) => [`addon-ui/${file.replace(/\.ts$/, ".js")}`, Buffer.from(stripTypeScriptTypes(readFileSync(at(src + file), "utf8")))]));
}

/** A ustar archive with nothing of this machine in it: the panel takes no other fields than these. */
function tar(files) {
  const blocks = Object.keys(files).sort().flatMap((name) => {
    const data = files[name];
    const header = Buffer.alloc(512);
    const octal = (value, size) => `${value.toString(8).padStart(size - 1, "0")}\0`;
    // The checksum is counted with spaces in its own place.
    const fields = [[name, 0], [octal(0o644, 8), 100], [octal(0, 8), 108], [octal(0, 8), 116], [octal(data.length, 12), 124], [octal(0, 12), 136], ["        0", 148], ["ustar\x0000", 257]];
    for (const [text, offset] of fields) header.write(text, offset, "latin1");
    header.write(`${octal(header.reduce((sum, byte) => sum + byte, 0), 7)} `, 148, "latin1");
    return [header, data, Buffer.alloc(-data.length & 511)];
  });
  return Buffer.concat([...blocks, Buffer.alloc(1024)]);
}

/** The process of an installation: it knows its bootstrap and the addons' listener, and keeps what its pages have called. */
export class Addon {
  /** The calls of the pages in their order: {method, params, role}. */
  calls = [];
  #name;
  #listener;
  #bootstrap;
  #answers;
  #token;
  #stopped = new AbortController();

  /** answers has a function of the params for each method the pages may call. */
  constructor(name, { listener, bootstrap, answers }) {
    this.#name = name;
    this.#listener = listener;
    this.#bootstrap = bootstrap;
    this.#answers = answers;
  }

  /** Shakes hands and gives the panel the pages; then the calls are answered until stop. */
  async start() {
    const { archive, manifest } = pack(this.#name);
    const session = await this.#ask("POST", "/session", { sdk: "addons-ui/1.0.0", addon_api: ["3.0"], ref: JSON.parse(manifest).ref, version: VERSION }, `Bootstrap ${this.#bootstrap}`);
    this.#token = session.token;
    if (!session.ui_bundle.have) await this.#ask("PUT", "/ui/bundle", archive);
    // As an SDK does: the interactive lane has a poll waiting while another item is answered.
    for (let i = 0; i < 2; i++) void this.#poll();
  }

  stop() {
    this.#stopped.abort();
  }

  async #poll() {
    while (!this.#stopped.signal.aborted) {
      try {
        const { items } = await this.#ask("POST", "/inbox/poll", { lanes: ["interactive", "control"], max: 10, wait_ms: POLL_WAIT_MS });
        for (const item of items) await this.#reply(item);
      } catch (error) {
        if (this.#stopped.signal.aborted) return;
        throw error;
      }
    }
  }

  async #reply(item) {
    try {
      await this.#ask("POST", `/inbox/${item.lease}`, this.#answer(item));
    } catch (error) {
      // The page has gone, and nobody waits for its answer.
      if (error.status !== 404) throw error;
    }
  }

  #answer({ kind, body, ctx }) {
    if (kind !== "ui.rpc") return { ok: true };
    this.calls.push({ method: body.method, params: body.params, role: ctx.caller.role });
    const answer = this.#answers[body.method];
    return answer ? { ok: true, result: answer(body.params) } : { ok: false, error: { code: "no_such_method" } };
  }

  async #ask(method, path, body, authorization = `Bearer ${this.#token}`) {
    const raw = Buffer.isBuffer(body);
    const response = await fetch(`${this.#listener}/api/v1/addon${path}`, {
      method, body: raw ? body : JSON.stringify(body), signal: this.#stopped.signal,
      headers: { Authorization: authorization, "Content-Type": raw ? "application/octet-stream" : "application/json" },
    });
    const text = await response.text();
    if (!response.ok) throw Object.assign(new Error(`${this.#name}: ${method} ${path}: ${response.status} ${text}`), { status: response.status });
    return text && JSON.parse(text);
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) process.stdout.write(pack(process.argv[2]).manifest);
