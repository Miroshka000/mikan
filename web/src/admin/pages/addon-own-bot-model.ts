// The manifest of a bot of the admin's own (own-bot of the site's docs): what the form of
// addon-own-bot.tsx asks him, checked, and the mikan.addon.json written of it.
import type { Schemas } from "../../api/client";
import type { Key } from "../../i18n";

/**
 * What a bot may ask for besides bot:holder, without which it is no bot. The preset ones are what the menu
 * of a subscription and its sales take; the others open more, so the admin turns them on himself.
 */
export const BOT_SCOPES = [
  { scope: "bot:notices", key: "notices", isPreset: true, why: { ru: "Писать подписчикам об оплатах и сроках", en: "Tell subscribers about payments and expiry" } },
  { scope: "accounts:read", key: "read", isPreset: true, why: { ru: "Показывать подписчику его подписку и баланс", en: "Show subscribers their subscription and balance" } },
  { scope: "accounts:act", key: "act", isPreset: true, why: { ru: "Менять меню и текущую подписку по просьбе подписчика", en: "Change the menu and the current subscription when the subscriber asks" } },
  { scope: "billing:invoice", key: "invoice", isPreset: true, why: { ru: "Продавать подписки и пополнять баланс", en: "Sell subscriptions and top up balances" } },
  { scope: "service:read", key: "service", isPreset: true, why: { ru: "Показывать название сервиса и адрес поддержки", en: "Show the name of the service and its support contact" } },
  { scope: "catalog:read", key: "catalog", isPreset: true, why: { ru: "Показывать тарифы и цены", en: "Show tariffs and prices" } },
  { scope: "accounts:link", key: "link", isPreset: false, why: { ru: "Переносить и отвязывать подписку с согласия владельца", en: "Transfer and unlink a subscription with its owner's consent" } },
  { scope: "bot:chats", key: "chats", isPreset: false, why: { ru: "Публиковать в чаты, которые выдаст админ", en: "Post to the chats the admin grants" } },
] as const;

type BotScope = (typeof BOT_SCOPES)[number]["scope"];

/** The form as typed. */
export type OwnBotForm = {
  name: string;
  runtime: "external" | "container";
  /** The image with its digest, name@sha256:…, of a container alone. */
  image: string;
  scopes: readonly BotScope[];
  /** Hosts the bot's links lead to, split by commas, spaces or lines. */
  links: string;
  messagesPerDay: string;
  /** Of accounts:link alone. */
  transfersPerDay: string;
};

export const NEW_BOT: OwnBotForm = {
  name: "own-bot",
  runtime: "external",
  image: "",
  scopes: BOT_SCOPES.filter((s) => s.isPreset).map((s) => s.scope),
  links: "",
  messagesPerDay: "1000",
  transfersPerDay: "10",
};

/** The most the budgets take (scopes.yaml), and the hosts of bot.links (manifest.schema.json). */
export const MESSAGES_MAX = 100_000;
export const TRANSFERS_MAX = 100;
export const LINKS_MAX = 32;

// The forms of manifest.schema.json.
const NAME = /^[a-z][a-z0-9-]{1,31}$/;
const IMAGE = /^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(\/[a-z0-9]+([._-][a-z0-9]+)*)+$/;
const HOST = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$/;
const IMAGE_MAX = 255;
const HOST_MAX = 253;

/** An image as docker names it: a tag may stand before the digest, which alone says what runs. */
const PINNED = /^(.+?)(?::\w[\w.-]{0,127})?@(sha256:[0-9a-f]{64})$/;

function readImage(typed: string): { image: string; digest: string } | null {
  const [, image, digest] = PINNED.exec(typed.trim()) ?? [];
  return image && digest && image.length <= IMAGE_MAX && IMAGE.test(image) ? { image, digest } : null;
}

/** The host in the manifest's form, a name in another alphabet in punycode; null for an address, a mask or no name. */
function readHost(typed: string): string | null {
  if (/[/:@?#*\\%]/.test(typed)) return null;
  try {
    const host = new URL(`https://${typed}`).hostname;
    return host.length <= HOST_MAX && HOST.test(host) ? host : null;
  } catch {
    return null;
  }
}

function readCount(typed: string, min: number, max: number): number | null {
  const n = Number(typed.trim());
  return /^\d+$/.test(typed.trim()) && n >= min && n <= max ? n : null;
}

type Problems = Partial<Record<"name" | "image" | "links" | "messagesPerDay" | "transfersPerDay", { key: Key; vars?: Record<string, string | number> }>>;

/** The manifest of the form, or what is wrong with it by field. */
export function ownBotManifest(form: OwnBotForm): { manifest: string } | { problems: Problems } {
  const problems: Problems = {};
  if (!NAME.test(form.name)) problems.name = { key: "ownBot.wrong.name" };
  const image = form.runtime === "container" ? readImage(form.image) : undefined;
  if (image === null) problems.image = { key: "ownBot.wrong.image" };
  const typedHosts = form.links.split(/[\s,]+/).filter(Boolean);
  const wrongHost = typedHosts.find((h) => readHost(h) === null);
  const links = [...new Set(typedHosts.map(readHost))];
  if (wrongHost !== undefined) problems.links = { key: "ownBot.wrong.host", vars: { host: wrongHost } };
  else if (links.length > LINKS_MAX) problems.links = { key: "ownBot.wrong.links", vars: { max: LINKS_MAX } };
  const messages = readCount(form.messagesPerDay, 0, MESSAGES_MAX);
  if (messages === null) problems.messagesPerDay = { key: "addonConsent.wantNumber", vars: { min: 0, max: MESSAGES_MAX } };
  const transfers = form.scopes.includes("accounts:link") ? readCount(form.transfersPerDay, 1, TRANSFERS_MAX) : undefined;
  if (transfers === null) problems.transfersPerDay = { key: "addonConsent.wantNumber", vars: { min: 1, max: TRANSFERS_MAX } };
  if (Object.keys(problems).length > 0) return { problems };
  const manifest = {
    manifest: 3,
    ref: `local/${form.name}`,
    // An unsigned addon is told apart by its manifest, not by its version: the same name again updates it.
    version: "1.0.0",
    name: { ru: form.name, en: form.name },
    description: { ru: "Свой бот вместо официального", en: "The admin's own bot instead of the official one" },
    engines: { "addon-api": ">=3.0 <4" },
    runtime: { type: form.runtime, ...image },
    permissions: [
      { scope: "bot:holder", limits: { messages_per_day: messages }, why: { ru: "Отвечать подписчикам в боте", en: "Answer subscribers in the bot" } },
      ...BOT_SCOPES.filter((s) => form.scopes.includes(s.scope)).map(({ scope, why }) => ({
        scope,
        ...(scope === "accounts:link" ? { limits: { transfers_per_day: transfers } } : {}),
        why,
      })),
    ],
    contributes: { bot: { holder: true, ...(links.length > 0 ? { links } : {}) } },
  };
  return { manifest: `${JSON.stringify(manifest, null, 2)}\n` };
}

/**
 * The handshake of a bot without an SDK, by the names own-bot of the site's docs gives its environment: the
 * panel takes the bot as running, and an approved update as in force, by nothing else. The bootstrap goes
 * through a pipe, for the list of processes shows the arguments of curl, and the answer, which has a token, nowhere.
 */
export const HANDSHAKE_COMMAND =
  `printf 'Authorization: Bootstrap %s\\n' "$(cat "$MIKAN_BOOTSTRAP_FILE")" | ` +
  `curl -sS -o /dev/null -w '%{http_code}\\n' -H @- -H 'Content-Type: application/json' ` +
  `-d '{"sdk":"curl","addon_api":["3.0"]}' "$MIKAN_API/api/v1/addon/session"`;

/** The installation, or its approved update, waits for a handshake. */
export const waitsHandshake = ({ state, next_grant }: Pick<Schemas["AddonInstallView"], "state" | "next_grant">): boolean => state === "installing" || !!next_grant;

/** A UID or a user's name as the command takes it (is_user of the installer), without the $ a shell would read. */
const OWNER = /^[A-Za-z0-9._@][A-Za-z0-9._@-]{0,63}$/;

/** The command that gives the bot's process its credentials; `isReady`: it names the user and may be run as it stands. */
export function credentialsCommand(iid: string, owner: string): { command: string; isReady: boolean } {
  const isReady = OWNER.test(owner);
  return { command: `mikan addon credentials ${iid} --owner ${isReady ? owner : "<uid>"}`, isReady };
}
