import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ImageOrigin } from "./addon-consent-facts";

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
