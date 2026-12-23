import { t, tMaybe } from "../i18n";

// Mirrors proto.Fingerprints: the uTLS profiles mihomo, Xray and sing-box all accept.
export const FINGERPRINTS = ["chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"] as const;

// Mirrors proto.RecommendedFingerprints: the browsers of today, and a random one of them. The
// rest of the list sends the hello of a browser nobody runs any more, or of none at all.
export const RECOMMENDED_FINGERPRINTS = ["chrome", "firefox", "safari", "random"] as const;
export const OUTDATED_FINGERPRINTS = FINGERPRINTS.filter((fp) => !(RECOMMENDED_FINGERPRINTS as readonly string[]).includes(fp));

/** Mirrors proto.DefaultFingerprint: what clients get when nothing picks one. */
export const DEFAULT_FINGERPRINT = "chrome";

const BROWSERS: Record<string, string> = {
  chrome: "Chrome",
  firefox: "Firefox",
  safari: "Safari (macOS)",
  ios: "Safari (iOS)",
  android: "Android (OkHttp)",
  edge: "Edge",
  "360": "360 Browser",
  qq: "QQ Browser",
};

export const isKnownFingerprint = (fp: string) => (FINGERPRINTS as readonly string[]).includes(fp);

/** Mirrors proto.OutdatedFingerprint: one of the list that is not recommended. An own value is the admin's call. */
export const isOutdatedFingerprint = (fp: string) => isKnownFingerprint(fp) && !(RECOMMENDED_FINGERPRINTS as readonly string[]).includes(fp);

/** Mirrors domain.FingerprintFor: what replaces an outdated one that must be named, the shared one when it is recommended, else Chrome. */
export const fingerprintFor = (shared: string) => ((RECOMMENDED_FINGERPRINTS as readonly string[]).includes(shared) ? shared : DEFAULT_FINGERPRINT);

/** Mirrors proto.ValidFingerprint: a known profile or an own one of the right shape. */
export const validFingerprint = (fp: string) => isKnownFingerprint(fp) || /^[a-z0-9_]{1,32}$/.test(fp);

/** What the select shows: a browser's name, what a random profile does, or the own value. */
export function fingerprintLabel(fp: string): string {
  if (fp === "random") return t("settings.fpRandom");
  if (fp === "randomized") return t("settings.fpRandomized");
  return BROWSERS[fp] ?? fp;
}

/** One line on what a profile of the list sends, in the apps on Citrus (Mikan, Kabosu) and in the others; "" for an own one. */
export function fingerprintAbout(fp: string): string {
  return isKnownFingerprint(fp) ? (tMaybe(`fingerprints.about.${fp}`) ?? "") : "";
}

/** What goes under a fingerprint picker: what the choice sends, and whether it is outdated. */
export type FingerprintNotesOf = {
  about: string;
  /** The pick is outdated: back is what the button puts in its place ("" the inherited default). */
  outdated: boolean;
  back: string;
  /** The pick is the inherited default, and the default (the shared one) is outdated: that one. */
  sharedOutdated: string;
};

/**
 * The notes of a choice. defaultLabel: the picker has a default option (""), and defaultFp is
 * what it sends when the panel knows it. The way back from an outdated pick is that default
 * where it is the shared one and a recommended one, else what replaces an outdated fingerprint
 * (the shared one when it is recommended, else Chrome).
 */
export function fingerprintNotes(value: string, own: boolean, p: { defaultLabel?: string; defaultFp?: string; shared?: string }): FingerprintNotesOf {
  const inherits = p.defaultLabel !== undefined && p.defaultFp !== undefined;
  const inherited = inherits && value === "" && !own ? (p.defaultFp ?? "") : "";
  const sends = own ? "" : value || inherited;
  const sharedBack = inherits && p.defaultFp === p.shared && !isOutdatedFingerprint(p.shared ?? "");
  return {
    about: fingerprintAbout(sends),
    outdated: !own && value !== "" && isOutdatedFingerprint(value),
    back: sharedBack ? "" : fingerprintFor(p.shared ?? ""),
    sharedOutdated: isOutdatedFingerprint(inherited) ? inherited : "",
  };
}
