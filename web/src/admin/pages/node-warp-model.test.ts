import { describe, expect, it } from "vitest";
import { ApiError, type Schemas } from "../../api/client";
import { t } from "../../i18n";
import { exitText, failedCheck, nodeDown, noReservedHint, setupRefusal, statusPill, whyDown } from "./node-warp-model";

type Warp = Schemas["WarpView"];
type WarpCheck = Schemas["WarpCheck"];

/** A check of WARP that passed, with `over` made. */
const checked = (over: Partial<WarpCheck> = {}): WarpCheck => ({ checked_at: "2026-12-11T09:00:00Z", ok: true, ...over });
/** A check WARP failed: Cloudflare did not answer over UDP. */
const failed = (over: Partial<WarpCheck> = {}) => checked({ ok: false, error: "timeout", ...over });
/** A check the node did not answer. */
const unasked = () => checked({ ok: false, error: "node_unreachable" });
/** WARP registered by the panel and on, not checked yet, with `over` made. */
const warp = (over: Partial<Warp> = {}): Warp => ({ configured: true, enabled: true, inbounds: [], plus: false, routes: [], source: "register", ...over });

describe("nodeDown", () => {
  it("is a check the node did not answer", () => {
    expect(nodeDown(unasked())).toBe(true);
  });
  it("is not a check WARP failed or passed, the unknown reason of an old node, or no check", () => {
    expect(nodeDown(failed())).toBe(false);
    expect(nodeDown(failed({ error: "unreachable" }))).toBe(false);
    expect(nodeDown(checked())).toBe(false);
    expect(nodeDown(undefined)).toBe(false);
  });
});

describe("statusPill", () => {
  it("says WARP is off, whatever its last check found", () => {
    expect(statusPill(warp({ enabled: false, status: checked() }))).toEqual({ tone: "off", text: t("warp.off") });
    expect(statusPill(warp({ enabled: false, status: failed() }))).toEqual({ tone: "off", text: t("warp.off") });
    expect(statusPill(warp({ enabled: false }))).toEqual({ tone: "off", text: t("warp.off") });
  });
  it("does not know before a check, or when the node did not answer it", () => {
    expect(statusPill(warp())).toEqual({ tone: "off", text: t("warp.unknown") });
    expect(statusPill(warp({ status: unasked() }))).toEqual({ tone: "off", text: t("warp.unknown") });
    // The node's silence wins over a check that says it passed.
    expect(statusPill(warp({ status: checked({ error: "node_unreachable" }) }))).toEqual({ tone: "off", text: t("warp.unknown") });
  });
  it("names WARP+ when Cloudflare answers so, and says it works otherwise", () => {
    expect(statusPill(warp({ status: checked({ warp: "plus" }) }))).toEqual({ tone: "ok", text: "WARP+" });
    expect(statusPill(warp({ plus: true, status: checked({ warp: "on" }) }))).toEqual({ tone: "ok", text: t("warp.works") });
    expect(statusPill(warp({ status: checked() }))).toEqual({ tone: "ok", text: t("warp.works") });
  });
  it("says it is down after a failed check", () => {
    expect(statusPill(warp({ status: failed() }))).toEqual({ tone: "bad", text: t("warp.down") });
    expect(statusPill(warp({ status: failed({ error: undefined }) }))).toEqual({ tone: "bad", text: t("warp.down") });
  });
});

describe("exitText", () => {
  it("names the address sites see and Cloudflare's data centre", () => {
    expect(exitText(checked({ ip: "104.28.10.7", colo: "AMS" }))).toBe("Сайты видят 104.28.10.7, дата-центр Cloudflare AMS");
    expect(exitText(checked({ ip: "104.28.10.7", colo: "AMS" }))).toBe(t("warp.exit", { ip: "104.28.10.7", colo: "AMS" }));
  });
  it("leaves out what the check did not tell", () => {
    expect(exitText(checked())).toBe(t("warp.exit", { ip: "", colo: "" }));
  });
  it("says traffic does not go out through WARP after a failed check", () => {
    expect(exitText(failed({ ip: "104.28.10.7", colo: "AMS" }))).toBe(t("warp.downText"));
  });
});

describe("failedCheck", () => {
  it("is the failed check of WARP that is on, the node's silence too", () => {
    const s = failed();
    expect(failedCheck(warp({ status: s }))).toBe(s);
    const silent = unasked();
    expect(failedCheck(warp({ status: silent }))).toBe(silent);
  });
  it("is none for WARP that is off, not checked yet, or working", () => {
    expect(failedCheck(warp({ enabled: false, status: failed() }))).toBeNull();
    expect(failedCheck(warp())).toBeNull();
    expect(failedCheck(warp({ status: checked() }))).toBeNull();
  });
});

describe("whyDown", () => {
  it("says why in the panel's words, with the endpoint where they name it", () => {
    expect(whyDown("timeout", "162.159.192.1:2408")).toBe(t("warp.why.timeout", { endpoint: "162.159.192.1:2408" }));
    expect(whyDown("timeout", "162.159.192.1:2408")).toContain("162.159.192.1:2408");
    expect(whyDown("timeout", undefined)).toBe(t("warp.why.timeout", { endpoint: "" }));
    expect(whyDown("node_unreachable", "162.159.192.1:2408")).toBe(t("warp.why.node_unreachable"));
  });
  it("takes a check without a reason for a failure", () => {
    expect(whyDown(undefined, undefined)).toBe(t("warp.why.failed"));
  });
  it("shows a reason it has no words for as its code, an empty one too", () => {
    expect(whyDown("quic_blocked", "162.159.192.1:2408")).toBe(t("warp.whyUnknown", { code: "quic_blocked" }));
    expect(whyDown("", undefined)).toBe(t("warp.whyUnknown", { code: "" }));
  });
});

describe("noReservedHint", () => {
  const own = { source: "import", no_reserved: true } as const;
  it("hints at Reserved for a config without it while WARP is on and does not work", () => {
    expect(noReservedHint(warp(own))).toBe(true);
    expect(noReservedHint(warp({ ...own, status: failed() }))).toBe(true);
    expect(noReservedHint(warp({ ...own, status: unasked() }))).toBe(true);
  });
  it("is quiet once WARP works, while it is off, and for a config with Reserved", () => {
    expect(noReservedHint(warp({ ...own, status: checked() }))).toBe(false);
    expect(noReservedHint(warp({ ...own, enabled: false }))).toBe(false);
    expect(noReservedHint(warp({ ...own, no_reserved: false, status: failed() }))).toBe(false);
    expect(noReservedHint(warp({ status: failed() }))).toBe(false);
  });
});

describe("setupRefusal", () => {
  const refusal = (location: string, message: string, value?: number) => new ApiError(422, { detail: "warp", errors: [{ location, message, value }] });
  it("says Cloudflare's refusal of a registration, which comes at the body, over the form", () => {
    expect(setupRefusal(refusal("body", "warp_refused_429"))).toBe(t("errors.api.warp_refused_429"));
    expect(setupRefusal(refusal("body", "warp_refused", 403))).toBe(t("errors.api.warp_refused", { value: 403 }));
    expect(setupRefusal(refusal("body", "warp_unreachable"))).toBe(t("errors.api.warp_unreachable"));
  });
  it("leaves to its field what the key's or the config's field says", () => {
    expect(setupRefusal(refusal("body.license", "warp_license_format"))).toBe("");
    expect(setupRefusal(refusal("body.config", "warp_conf_incomplete"))).toBe("");
  });
  it("says a failure without fields, and nothing without a failure", () => {
    expect(setupRefusal(new ApiError(503, {}))).toBe(t("errors.nodeDown"));
    expect(setupRefusal(null)).toBe("");
  });
});
