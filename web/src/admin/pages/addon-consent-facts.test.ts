import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import { Changes, ImageOrigin, Suspension } from "./addon-consent-facts";
import type { ConsentWindow } from "./addon-consent-model";

const BUILD = { image_id: `sha256:${"ab".repeat(32)}`, context_sha256: "cd".repeat(32), from: ["FROM <img src=x onerror=alert(1)>"], external: ["ADD \u202Ehttps://acme.dev/x /x"], built_at: "2026-12-22T10:00:00Z" };
const render = (build: typeof BUILD | undefined) => renderToStaticMarkup(createElement(ImageOrigin, { build }));

describe("what an image is built from", () => {
  it("is shown as text, each line in a direction of its own", () => {
    const html = render(BUILD);
    expect(html).toContain("<bdi>FROM &lt;img src=x onerror=alert(1)&gt;</bdi>");
    expect(html).toContain(`<bdi>${BUILD.external[0]}</bdi>`);
    expect(html).toContain(BUILD.context_sha256);
  });
  it("is not there for an image the server did not build", () => {
    expect(render(undefined)).toBe("");
  });
});

describe("a suspension the approval lifts", () => {
  it("is told with its reason, and not where there is none", () => {
    const html = renderToStaticMarkup(createElement(Suspension, { suspended: { reason: "emergency_stop", at: "2026-12-23T10:00:00Z" } }));
    expect(html).toContain(t("addonInstall.reason.emergency_stop"));
    expect(html).toContain(t("addonConsent.suspended.lifts"));
    expect(renderToStaticMarkup(createElement(Suspension, { suspended: undefined }))).toBe("");
  });
});

describe("what an update changes", () => {
  it("has a new key of the publisher apart from what widens", () => {
    const diff = { added: [], widened: [{ axis: "publisher", text: "Key: a → b" }, { axis: "limit", text: "Days: 1 → 2" }], withheld: [], narrowed: [], removed: [], widens: true, base_unknown: false };
    const html = renderToStaticMarkup(createElement(Changes, { w: { installed_version: "1.0.0", diff } as unknown as ConsentWindow }));
    const [replaced, widened] = ["Key: a → b", "Days: 1 → 2"].map((text) => html.indexOf(text));
    expect(html.match(/font-medium/g)).toHaveLength(2);
    expect(replaced).toBeGreaterThan(0);
    expect(widened).toBeGreaterThan(replaced ?? 0);
  });
});
