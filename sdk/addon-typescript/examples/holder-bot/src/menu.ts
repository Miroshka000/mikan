import type { Ctx, Offer } from "@getmikan/addon-sdk";
import { invoiceScreen, linkScreen, menuScreen, methodsScreen, type Screen } from "./screens.ts";
import { welcomeOf, type Settings } from "./settings.ts";
import type { Telegram } from "./telegram.ts";

/** One subscriber's update, or a notice of what he did. */
export interface Turn {
  telegram: Telegram;
  ctx: Ctx<Settings>;
  chat: number;
  /** The handle of his account. */
  account: string;
}

const OFFER_GONE: Screen = { text: "Это предложение уже недоступно. Откройте меню: /menu" };

const show = ({ telegram, ctx, chat }: Turn, screen: Screen): Promise<void> => telegram.send({ chat_id: chat, ...screen }, ctx.signal);

/** One request reads all the menu shows. */
export async function showMenu(turn: Turn): Promise<void> {
  const { ctx, account } = turn;
  await show(turn, menuScreen(welcomeOf(ctx.settings), await ctx.api.accounts.getAccount(account, { expand: "subscriptions,offers,balance" })));
}

/** Asks how to pay. The price depends on it: Stars have their own, and the balance its currency. */
export async function choose(turn: Turn, user: number, id: string): Promise<void> {
  const offer = await readOffer(turn, user, id);
  await show(turn, offer && offer.prices.length > 0 ? methodsScreen(offer) : OFFER_GONE);
}

/**
 * Has the panel make the invoice. The SDK gives the call a key made of the update, so an update
 * that comes again gets the same invoice, and a second press a new one.
 */
export async function pay(turn: Turn, user: number, id: string, method: string): Promise<void> {
  const offer = await readOffer(turn, user, id);
  if (offer === undefined) return show(turn, OFFER_GONE);
  // The way to pay may have gone since the button was drawn: the others are shown.
  if (!offer.prices.some((price) => price.method === method)) return show(turn, offer.prices.length > 0 ? methodsScreen(offer) : OFFER_GONE);
  const body = { kind: offer.kind, offer: offer.id, method, ...(offer.user !== undefined && { user: offer.user }) };
  await show(turn, invoiceScreen(await turn.ctx.api.accounts.createAccountInvoice(turn.account, body)));
}

export const sendLink = (turn: Turn, user: number): Promise<void> => show(turn, linkScreen(user));

/**
 * Reads an offer anew: since the button was drawn it may have gone, or have another price. Several
 * subscriptions may have an offer of one id; user is 0 for a new one.
 */
async function readOffer({ ctx, account }: Turn, user: number, id: string): Promise<Offer | undefined> {
  const { offers = [] } = await ctx.api.accounts.getAccount(account, { expand: "offers" });
  return offers.find((offer) => offer.id === id && (offer.user ?? 0) === user);
}
