// What the editor of the subscription page shows of the draft: the page as its visitors will
// see it, and whether the brand's colour the page asks for is missing.
import { COLOR, type Asset, type Form, type View } from "./sub-page/parts";

/** The page the preview shows, the draft it shows it with, and whether the page asks for a brand colour it lacks. */
type ShownPage = { view: View; draft: Form; accentMissing: boolean };

/**
 * The page as the preview shows it from the draft: the panel's as it is, or with group (the
 * group's own images) a group's own page.
 */
export function shownPage(v: View, draft: Form, group?: { logo?: Asset; background?: Asset }): ShownPage {
  // A group's own page without a colour of its own takes the panel's.
  const accentShown = draft.brand_accent.trim() || (group ? v.brand_accent : "");
  const accentMissing = draft.config.look.accent === "brand" && !COLOR.test(accentShown);
  if (!group) return { view: v, draft, accentMissing };
  // The preview shows the page as the group's clients will: the group's own brand over the panel's.
  return { view: { ...v, brand: draft.brand.trim() || v.brand, logo: group.logo ?? v.logo, background: group.background ?? v.background }, draft: { ...draft, brand_accent: accentShown }, accentMissing };
}
