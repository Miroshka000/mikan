import type { AddonBotChat, Ctx, Problem, Verdict } from "@getmikan/addon-sdk";

/** The form of the settings in mikan.addon.json. */
export interface Settings {
  welcome_text: string;
  post_payments: boolean;
  /** One of the granted chats: the panel offers no other. */
  staff_chat: number;
  status_url: string;
}

const WELCOME_MAX = 1000;
const STATUS_TIMEOUT_MS = 8_000;

/** A field the admin left empty has no value: the defaults are the addon's. */
export const welcomeOf = ({ welcome_text = "Здравствуйте! Это ваш VPN-бот." }: Readonly<Partial<Settings>>): string => welcome_text;

/** The chats the admin has granted on the addon's page, none without the optional permission. */
export async function grantedChats(ctx: Ctx<Settings>): Promise<readonly AddonBotChat[]> {
  return ctx.can("bot:chats") ? (await ctx.api.bot.listBotChats()).items : [];
}

/** Looks at what the admin is about to save, after the panel has checked it by the manifest. */
export function checkForm({ welcome_text = "", status_url = "" }: Readonly<Partial<Settings>>): Problem[] {
  const problems: Problem[] = [];
  if ([...welcome_text].length > WELCOME_MAX) {
    problems.push({ field: "welcome_text", code: "too_long", message: { ru: `Не длиннее ${WELCOME_MAX} знаков`, en: `At most ${WELCOME_MAX} characters` } });
  }
  if (status_url !== "" && !status_url.startsWith("https://")) {
    problems.push({ field: "status_url", code: "not_https", message: { ru: "Нужен адрес https://", en: "An https:// address is needed" } });
  }
  return problems;
}

/** Answers the button Check: the status page opens, and the chat to post to is granted. */
export async function checkBot(ctx: Ctx<Settings>): Promise<Verdict> {
  const { status_url, post_payments = true, staff_chat } = ctx.settings;
  const problems: Problem[] = [];
  if (status_url && !(await opens(status_url, ctx))) {
    problems.push({ field: "status_url", code: "unreachable", message: { ru: "Страница статуса не открылась", en: "The status page does not open" } });
  }
  if (post_payments && ctx.can("bot:chats") && !(await grantedChats(ctx)).some(({ id }) => staff_chat === undefined || id === staff_chat)) {
    problems.push({ field: "post_payments", code: "no_chat", message: { ru: "Выдайте аддону чат персонала на его странице", en: "Grant the addon a staff chat on its page" } });
  }
  return problems.length > 0 ? { status: "warn", problems } : {}; // the bot works all the same
}

/** The SDK has the global fetch go through the proxy of the container. */
async function opens(page: string, ctx: Ctx<Settings>): Promise<boolean> {
  try {
    const answer = await fetch(page, { signal: AbortSignal.any([ctx.signal, AbortSignal.timeout(STATUS_TIMEOUT_MS)]) });
    await answer.body?.cancel();
    if (!answer.ok) ctx.log.warn("the status page does not open", { status: answer.status });
    return answer.ok;
  } catch (reason) {
    ctx.log.warn("the status page does not open", { reason });
    return false;
  }
}
