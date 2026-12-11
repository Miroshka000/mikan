// Whether the page on screen shows a block, and where: the Mini App asks it of the sections it
// builds itself, outside the page's blocks (the offers and promo codes for an account without a
// subscription). The panel takes promo codes only where the page shows the promo block, and
// sells only where it shows the shop block, so a section it would refuse does not show either.

/** What these rules read of the page: its blocks in order, each with its type and switch. */
type Blocks = { readonly blocks: readonly { readonly type: string; readonly on: boolean }[] };

/** The page has a block of this type and it is on. No such block: false. */
export function isBlockOn(config: Blocks, type: string): boolean {
  return config.blocks.some((b) => b.type === type && b.on);
}

/** What the Mini App offers an account without a subscription. */
export type NewAccountOffers = { trial: boolean; free: boolean; plans: boolean; promo: boolean };

/**
 * The priced trial, the free plan, the plans of a new subscription and, with them, promo codes:
 * all of it only while the page shows its shop block, as the panel sells only there
 * (subsrc.shopClosed). Without a subscription a promo code only takes a price off a purchase, so
 * it shows with the plans, and with its own block.
 */
export function newAccountOffers(
  shop: { readonly allow_new: boolean; readonly offers: readonly unknown[]; readonly trial?: unknown; readonly free?: unknown } | null | undefined,
  shopOn: boolean,
  promoOn: boolean,
): NewAccountOffers {
  if (!shop || !shopOn) return { trial: false, free: false, plans: false, promo: false };
  const plans = shop.allow_new && shop.offers.length > 0;
  return { trial: !!shop.trial, free: !!shop.free, plans, promo: plans && promoOn };
}

/** The promo and shop blocks that are on, in the page's order. */
export function newAccountBlocks(config: Blocks): ("promo" | "shop")[] {
  return config.blocks.flatMap((b) => (b.on && (b.type === "promo" || b.type === "shop") ? [b.type] : []));
}
