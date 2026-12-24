// The chats an addon that holds the bot publishes in, apart from their screen. What the addon could send
// to a chat, and how dangerous that is, the panel says, not the browser.
import { ApiError, codeText, type Schemas } from "../../api/client";
import type { ChatRef } from "../../api/hooks/addons-v3";
import { ADDON_ERRORS } from "../../gen/addons";
import { t, tMaybe } from "../../i18n";
import { localized } from "../../lib/localized";
import type { Reauth } from "../reauth-fields";

export type Chat = Schemas["AddonChatView"];
type ChatCard = Schemas["AddonChatCard"];
export type ChatCheck = Schemas["AddonChatCheck"];

/** A chat is granted whole or by topics, each a grant of its own. */
export const chatKey = (c: ChatCard): string => `${c.id}/${c.thread_id ?? 0}`;

/** What Telegram says of a chat, in one line. */
export function chatFacts(c: ChatCard): string {
  return [t(`addonChats.type.${c.type}`), c.username ? `@${c.username}` : "", c.thread_id ? t("addonChats.topic", { n: c.thread_id }) : "", c.members === undefined ? "" : t("addonChats.members", { n: c.members })].filter(Boolean).join(" · ");
}

/** Why the addon no longer writes to a chat granted to it; undefined while it may. */
export function lostText(c: Pick<Chat, "reason" | "revoked_at">): string | undefined {
  if (!c.reason && !c.revoked_at) return undefined;
  return tMaybe(`addonChats.reason.${c.reason}`) ?? t("addonChats.reason.other");
}

/** The chats a setting may name: those in force, each once, whatever topics of it are granted. Of one title, as a channel and its discussion often are, each is told by its kind and id too. */
export function openChats(chats: readonly Chat[]): { id: number; name: string }[] {
  const open = [...new Map(chats.filter((c) => !lostText(c)).map((c) => [c.id, c])).values()];
  const titles = open.map((c) => c.title || String(c.id));
  return open.map((c, i) => {
    const title = titles[i] ?? "";
    const isShared = titles.indexOf(title) !== titles.lastIndexOf(title);
    return { id: c.id, name: isShared ? [title, t(`addonChats.type.${c.type}`), c.username ? `@${c.username}` : "", c.id].filter(Boolean).join(" · ") : title };
  });
}

/** The chat the admin typed, or what is wrong with the number of its topic. An empty one means the whole chat. */
export function readRef(chat: string, topic: string): { ref: ChatRef } | { error: string } {
  const typed = topic.trim();
  if (!typed) return { ref: { chat: chat.trim() } };
  const thread = Number(typed);
  if (!/^\d+$/.test(typed) || !Number.isSafeInteger(thread) || thread === 0) return { error: t("addonChats.threadWrong") };
  return { ref: { chat: chat.trim(), thread_id: thread } };
}

/** The lines of what the addon reads and could send to the chat, as the panel gives them. None with critical permissions: the panel does not know. */
export function readsOf({ reads, danger }: Pick<ChatCheck, "reads" | "danger">): { lines: string[]; none?: string } {
  const lines = reads.map((line) => localized(line, "")).filter(Boolean);
  if (lines.length > 0) return { lines };
  return { lines, none: t(danger === "crit" ? "addonChats.readsUnknown" : "addonChats.readsNothing") };
}

/** Whether the admin may send his word for the checked chat: one with critical permissions takes his password. */
export const mayGrant = ({ requires_reauth: withPassword }: Pick<ChatCheck, "requires_reauth">, { password }: Reauth): boolean => !withPassword || password !== "";

export type ChatRefusal = { chat?: string; thread?: string; reauth: Partial<Reauth>; /** What stands at no field. */ text?: string; /** The chat or the permissions are no longer those of the check. */ changed?: boolean };

/** Why the panel would not check a chat or grant it. */
export function chatRefusalOf(e: unknown): ChatRefusal {
  if (!(e instanceof ApiError)) return { reauth: {}, text: codeText(e) };
  if (e.detail === "chat_not_owned") return { reauth: {}, chat: notOwnedText(e) };
  const { chat, thread_id: thread, password, totp } = e.fields;
  const isPlaced = chat || thread || password || totp;
  return { chat, thread, reauth: { password, totp }, text: isPlaced ? undefined : codeText(e), changed: e.detail === "permissions_changed" };
}

/** The contract's words for why the chat is not the admin's to grant. */
function notOwnedText(e: ApiError): string {
  const reasons: Record<string, { ru: string; en: string } | undefined> = ADDON_ERRORS.chat_not_owned.values;
  return localized(reasons[String(e.refusals[0]?.value)], codeText(e));
}
