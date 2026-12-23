import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import { BOT_SCOPES, credentialsCommand, HANDSHAKE_COMMAND, LINKS_MAX, NEW_BOT, ownBotManifest, waitsHandshake, type OwnBotForm } from "./addon-own-bot-model";

/** The panel's own check reads the same files (TestCheckManifestOfOwnBot): a glob, not an import, as tsc of the image has neither. */
const GOLDEN = "../../../../testdata/addons-v3/own-bot";
const [docs = ""] = Object.values(import.meta.glob<string>("../../../../site/src/content/docs/addons-v3/own-bot.mdx", { query: "?raw", import: "default", eager: true }));

const DIGEST = `sha256:${"ab".repeat(32)}`;
const FULL: Partial<OwnBotForm> = { scopes: BOT_SCOPES.map((s) => s.scope), links: "shop.example, Help.Example\nпример.рф shop.example", messagesPerDay: "5000", transfersPerDay: "20" };

const written = (form: Partial<OwnBotForm>) => {
  const made = ownBotManifest({ ...NEW_BOT, ...form });
  if ("problems" in made) throw new Error(JSON.stringify(made.problems));
  return made.manifest;
};
const wrongOf = (form: Partial<OwnBotForm>) => {
  const made = ownBotManifest({ ...NEW_BOT, ...form });
  return "problems" in made ? Object.keys(made.problems) : [];
};

describe("the manifest of the admin's own bot", () => {
  it("is the one the panel's check is held to", async () => {
    await expect(written({})).toMatchFileSnapshot(`${GOLDEN}/external.json`);
    await expect(written({ ...FULL, runtime: "container", image: `ghcr.io/acme/bot:1.2@${DIGEST}` })).toMatchFileSnapshot(`${GOLDEN}/container.json`);
  });

  it("is the example of the docs", () => {
    const example = /```json\r?\n([^`]*"manifest": 3[^`]*)```/.exec(docs)?.[1];
    expect(JSON.parse(example ?? "null")).toEqual(JSON.parse(written({})));
  });

  it("asks for what is ticked and nothing else, whatever the combination", () => {
    const { permissions: all } = JSON.parse(written(FULL)) as { permissions: { scope: string }[] };
    for (let set = 0; set < 1 << BOT_SCOPES.length; set++) {
      const scopes = BOT_SCOPES.filter((_, i) => set & (1 << i)).map((s) => s.scope);
      const { permissions } = JSON.parse(written({ ...FULL, scopes })) as { permissions: { scope: string }[] };
      expect(permissions).toEqual(all.filter(({ scope }) => scope === "bot:holder" || scopes.some((s) => s === scope)));
    }
  });

  it("forgets what is not of the choice made", () => {
    const manifest = written({ image: "typed before", transfersPerDay: "" });
    expect(manifest).not.toContain("typed before");
    expect(manifest).not.toContain("transfers_per_day");
  });
});

it.each<[string, Partial<OwnBotForm>, string[]]>([
  ["a name of other letters", { name: "Мой бот" }, ["name"]],
  ["a name of one letter", { name: "b" }, ["name"]],
  ["an image without a digest", { runtime: "container", image: "ghcr.io/acme/bot:1.2" }, ["image"]],
  ["no image", { runtime: "container" }, ["image"]],
  ["an address for a host", { links: "https://shop.example/buy" }, ["links"]],
  ["a mask", { links: "*.shop.example" }, ["links"]],
  ["an IP address", { links: "192.0.2.1" }, ["links"]],
  ["too many hosts", { links: Array.from({ length: LINKS_MAX + 1 }, (_, i) => `h${i}.example`).join(" ") }, ["links"]],
  ["budgets out of bounds", { scopes: ["accounts:link"], messagesPerDay: "100001", transfersPerDay: "0" }, ["messagesPerDay", "transfersPerDay"]],
  ["budgets that are no numbers", { messagesPerDay: "1e3" }, ["messagesPerDay"]],
])("refuses %s", (_, form, fields) => {
  expect(wrongOf(form)).toEqual(fields);
});

it("the handshake of a bot without an SDK is the command of the docs, asked for while something waits for it", () => {
  expect(docs).toContain(HANDSHAKE_COMMAND);
  expect(waitsHandshake({ state: "installing" })).toBe(true);
  expect(waitsHandshake({ state: "running" })).toBe(false);
  expect(waitsHandshake({ state: "running", next_grant: {} as Schemas["AddonGrantView"] })).toBe(true);
});

it.each([
  ["1001", "mikan addon credentials local-bot --owner 1001", true],
  ["svc.bot@corp", "mikan addon credentials local-bot --owner svc.bot@corp", true],
  ["", "mikan addon credentials local-bot --owner <uid>", false],
  ["bot; reboot", "mikan addon credentials local-bot --owner <uid>", false],
  ["-x", "mikan addon credentials local-bot --owner <uid>", false],
])("the command for the user %j", (owner, command, isReady) => {
  expect(credentialsCommand("local-bot", owner)).toEqual({ command, isReady });
});
