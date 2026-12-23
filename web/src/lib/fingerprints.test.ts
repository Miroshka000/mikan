import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { FINGERPRINTS, fingerprintAbout, fingerprintFor, fingerprintNotes, isOutdatedFingerprint, OUTDATED_FINGERPRINTS, RECOMMENDED_FINGERPRINTS } from "./fingerprints";

describe("fingerprints", () => {
  it("splits the list as proto.OutdatedFingerprint does", () => {
    expect([...RECOMMENDED_FINGERPRINTS, ...OUTDATED_FINGERPRINTS].sort()).toEqual([...FINGERPRINTS].sort());
    expect(OUTDATED_FINGERPRINTS).toEqual(["ios", "android", "edge", "360", "qq", "randomized"]);
    for (const fp of RECOMMENDED_FINGERPRINTS) expect(isOutdatedFingerprint(fp)).toBe(false);
    for (const fp of OUTDATED_FINGERPRINTS) expect(isOutdatedFingerprint(fp)).toBe(true);
    // An own value and none at all are not judged.
    for (const fp of ["", "chrome120", "firefox160"]) expect(isOutdatedFingerprint(fp)).toBe(false);
  });

  it("replaces an outdated one with the shared one when it is recommended, else with Chrome", () => {
    expect(fingerprintFor("firefox")).toBe("firefox");
    expect(fingerprintFor("random")).toBe("random");
    expect(fingerprintFor("ios")).toBe("chrome");
    expect(fingerprintFor("chrome120")).toBe("chrome");
    expect(fingerprintFor("")).toBe("chrome");
  });

  it("has a line for every profile of the list and none for an own one", () => {
    for (const fp of FINGERPRINTS) expect(fingerprintAbout(fp)).toBe(t(`fingerprints.about.${fp}` as Parameters<typeof t>[0]));
    expect(fingerprintAbout("chrome120")).toBe("");
    expect(fingerprintAbout("")).toBe("");
  });

  it("says what the choice of a protocol sends and how an outdated one goes back", () => {
    const protocol = { defaultLabel: "As in settings", defaultFp: "chrome", shared: "chrome" };
    // The inherited default: what the shared one sends.
    expect(fingerprintNotes("", false, protocol)).toEqual({ about: fingerprintAbout("chrome"), outdated: false, back: "", sharedOutdated: "" });
    // An outdated pick goes back to the shared one, by clearing the protocol's own.
    expect(fingerprintNotes("ios", false, protocol)).toMatchObject({ about: fingerprintAbout("ios"), outdated: true, back: "" });
    // The shared one is outdated too: the default says so, and an outdated pick goes to Chrome.
    const old = { ...protocol, defaultFp: "edge", shared: "edge" };
    expect(fingerprintNotes("", false, old)).toMatchObject({ about: fingerprintAbout("edge"), outdated: false, sharedOutdated: "edge" });
    expect(fingerprintNotes("qq", false, old)).toMatchObject({ outdated: true, back: "chrome" });
    // An own value is the admin's call: no line, no warning.
    expect(fingerprintNotes("chrome120", true, protocol)).toEqual({ about: "", outdated: false, back: "", sharedOutdated: "" });
  });

  it("puts the shared one or Chrome back where the picker has no inherited default", () => {
    // The shared one itself: back to Chrome.
    expect(fingerprintNotes("android", false, {})).toMatchObject({ outdated: true, back: "chrome" });
    // An external proxy: "" is the core's own, so the shared one is named, or Chrome.
    const proxy = { defaultLabel: "As the core does", shared: "safari" };
    expect(fingerprintNotes("360", false, proxy)).toMatchObject({ outdated: true, back: "safari" });
    expect(fingerprintNotes("360", false, { ...proxy, shared: "ios" })).toMatchObject({ outdated: true, back: "chrome" });
    expect(fingerprintNotes("", false, proxy)).toMatchObject({ about: "", outdated: false, sharedOutdated: "" });
  });
});
