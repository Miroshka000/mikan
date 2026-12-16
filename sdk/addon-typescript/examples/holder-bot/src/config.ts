import { readFileSync } from "node:fs";

// the addons-v3/runtime docs: the host gives the container MIKAN_API, MIKAN_BOT_API and two files in /run/mikan.
// The *_FILE variables are this example's own: a process of the admin (runtime external,
// the addons-v3/own-bot docs) gets the same files from `mikan addon credentials` at a path of its choice.

export type Env = Record<string, string | undefined>;

const DEFAULT_BOOTSTRAP_FILE = "/run/mikan/bootstrap";
const DEFAULT_BOT_TOKEN_FILE = "/run/mikan/bot_token";
const MANIFEST_FILE = new URL("../mikan.addon.json", import.meta.url);

export interface Config {
  apiBase: string;
  botApiBase: string;
  bootstrapFile: string;
  botTokenFile: string;
  ref: string;
  version: string;
}

export function loadConfig(env: Env): Config {
  const manifest = JSON.parse(readFileSync(MANIFEST_FILE, "utf8")) as { ref: string; version: string };
  return {
    apiBase: trimSlash(required(env, "MIKAN_API")),
    botApiBase: trimSlash(required(env, "MIKAN_BOT_API")),
    bootstrapFile: env.MIKAN_BOOTSTRAP_FILE ?? DEFAULT_BOOTSTRAP_FILE,
    botTokenFile: env.MIKAN_BOT_TOKEN_FILE ?? DEFAULT_BOT_TOKEN_FILE,
    ref: manifest.ref,
    version: manifest.version,
  };
}

// Read on every use, not cached: `mikan addon rotate` writes new files (the addons-v3/runtime docs).
export function readBootstrap(file: string): string {
  return readToken(file, (v) => v.startsWith("mab_"), "mab_…");
}

export function readBotToken(file: string): string {
  return readToken(file, (v) => /^\d+:mbt_/.test(v), "<n>:mbt_…");
}

function readToken(file: string, valid: (v: string) => boolean, shape: string): string {
  const value = readFileSync(file, "utf8").trim();
  // The message names the file and the expected shape, never the value.
  if (!valid(value)) throw new Error(`${file} does not hold a token of the form ${shape}`);
  return value;
}

function required(env: Env, name: string): string {
  const value = env[name];
  if (!value) throw new Error(`${name} is not set: the host sets it in the add-on container (the addons-v3/runtime docs)`);
  return value;
}

function trimSlash(url: string): string {
  return url.replace(/\/+$/, "");
}
