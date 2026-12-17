import type { BotContext } from "../context.ts";
import type { SettingsProblem } from "../types.ts";
import { validateSettings } from "../settings.ts";
import { logInfo } from "../log.ts";

// The control lane (the addons-v3/runtime docs): one item at a time, 10–60 s each. configure and check are the
// admin's «Сохранить» and «Проверить» on the add-on page (the addons-v3/runtime docs); settings.changed follows
// every save; grant.changed comes after a consent change or a chat grant (the addons-v3/bot docs); stop asks
// for a clean exit.

export type ControlResult = Record<string, unknown>;

interface ConfigureBody {
  settings?: Record<string, unknown>;
}

export async function handleControl(ctx: BotContext, kind: string, body: unknown): Promise<ControlResult> {
  switch (kind) {
    case "configure":
      return configure(ctx, (body ?? {}) as ConfigureBody);
    case "check":
      return check(ctx);
    case "settings.changed":
      // Every save comes here, forced and unchecked ones too: work with what the panel saved.
      await ctx.settings.load();
      return {};
    case "grant.changed":
      return grantChanged(ctx);
    case "stop":
      ctx.requestStop("stop item from the panel");
      return {};
    default:
      // A new 3.x minor may add kinds: answer empty rather than fail the item.
      logInfo("control kind ignored", { kind });
      return {};
  }
}

// The admin sees problems next to the fields and may still save anyway, so the proposed
// values are only checked here; the saved ones come with settings.changed.
function configure(ctx: BotContext, body: ConfigureBody): ControlResult {
  const problems = validateSettings(body.settings ?? {}, ctx.chats.list());
  if (problems.length > 0) return { ok: false, problems };
  return { ok: true };
}

async function check(ctx: BotContext): Promise<ControlResult> {
  const settings = ctx.settings.get();
  const problems: SettingsProblem[] = [];
  if (settings.postPayments && !ctx.chats.pick(settings.staffChat)) {
    problems.push({ field: "staff_chat", code: "no_chat", message: { ru: "Нет выданного чата для постов об оплатах" } });
  }
  if (settings.statusUrl) {
    const probe = await ctx.probeUrl(settings.statusUrl);
    if (!probe.ok) {
      problems.push({ field: "status_url", code: "unreachable", message: { ru: `Страница статуса недоступна: ${probe.detail}` } });
    }
  }
  return { status: problems.length === 0 ? "ok" : "warn", problems };
}

// The handshake answers with the current grant, so a new session is how the add-on
// learns which optional scopes it has now; the chat list follows the grant.
async function grantChanged(ctx: BotContext): Promise<ControlResult> {
  await ctx.session.renew();
  await ctx.chats.refresh();
  return {};
}
