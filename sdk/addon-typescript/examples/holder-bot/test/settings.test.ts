// configure only proposes values; the saved ones, forced and unchecked saves included, come
// with settings.changed (the addons-v3/runtime docs). The handlers run against a stand-in
// panel that answers the settings, so no socket is opened.
import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { buildContext } from "../src/app.ts";
import type { BotContext } from "../src/context.ts";
import { loadConfig } from "../src/config.ts";
import { handleControl } from "../src/handlers/control.ts";
import type { HttpResponse, Transport } from "../src/http.ts";

const API = "http://panel.test";

interface StandInPanel {
  transport: Transport;
  save(values: Record<string, unknown>): void;
  settingsReads(): number;
}

function standInPanel(saved: Record<string, unknown>): StandInPanel {
  let values = saved;
  let reads = 0;
  const transport: Transport = async (req) => {
    if (req.method === "GET" && req.url === `${API}/api/v1/addon/settings`) {
      reads++;
      return answer(200, { values, secrets: {}, rev: reads, verified: "ok" });
    }
    return answer(404, { detail: "not_found" });
  };
  return {
    transport,
    save: (next) => {
      values = next;
    },
    settingsReads: () => reads,
  };
}

function answer(status: number, json: unknown): HttpResponse {
  return { status, header: () => null, json };
}

function context(transport: Transport): BotContext {
  const env = { MIKAN_API: API, MIKAN_BOT_API: API };
  return buildContext({
    config: loadConfig(env),
    env,
    transport,
    readBootstrap: () => "mab_test",
    botToken: "0:mbt_test",
    onStop: (reason) => assert.fail(`unexpected stop: ${reason}`),
  });
}

describe("settings", () => {
  it("configure checks the proposed values and keeps the saved ones", async () => {
    const panel = standInPanel({ welcome_text: "saved" });
    const ctx = context(panel.transport);
    await ctx.settings.load();

    const result = await handleControl(ctx, "configure", { settings: { welcome_text: "proposed" } });

    assert.deepEqual(result, { ok: true });
    assert.equal(ctx.settings.get().welcomeText, "saved");
  });

  it("settings.changed reads the saved values again", async () => {
    const panel = standInPanel({ welcome_text: "old" });
    const ctx = context(panel.transport);
    await ctx.settings.load();
    panel.save({ welcome_text: "forced" });

    const result = await handleControl(ctx, "settings.changed", { rev: 2 });

    assert.deepEqual(result, {});
    assert.equal(panel.settingsReads(), 2);
    assert.equal(ctx.settings.get().welcomeText, "forced");
  });
});
