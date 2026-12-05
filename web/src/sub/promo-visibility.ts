// Whether the page on screen shows a block: the Mini App asks it of the sections it builds
// itself, outside the page's blocks (promo codes for an account without a subscription). The
// panel takes promo codes only where the page shows the promo block, so a section it would
// refuse does not show either.

/** The page has a block of this type and it is on. No such block: false. */
export function isBlockOn(config: { readonly blocks: readonly { readonly type: string; readonly on: boolean }[] }, type: string): boolean {
  return config.blocks.some((b) => b.type === type && b.on);
}
