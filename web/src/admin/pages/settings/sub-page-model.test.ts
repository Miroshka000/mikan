import { describe, expect, it } from "vitest";
import { shownPage } from "./sub-page-model";
import type { Asset, Config, Form, Look, View } from "./sub-page/parts";

const asset = (name: string): Asset => ({ name, hash: `h-${name}`, content_type: "image/png", size: 1024, updated_at: 1 });

/** A page whose look takes accent: the rest of the page plays no part here. */
const page = (accent: Look["accent"]) => ({ look: { accent } }) as Config;

const panel: View = { brand: "Mikan VPN", brand_accent: "#F07A2E", config: page("brand"), defaults: page("theme"), logo: asset("logo"), background: asset("background") };

const form = (edit: Partial<Form> = {}): Form => ({ config: page("brand"), brand_accent: "#F07A2E", brand: "", ...edit });

describe("shownPage", () => {
  it("shows the panel's page and the draft as they are", () => {
    const draft = form();
    const shown = shownPage(panel, draft);
    expect(shown.view).toBe(panel);
    expect(shown.draft).toBe(draft);
    expect(shown.accentMissing).toBe(false);
  });

  it("asks for the brand's colour only where the look takes it", () => {
    expect(shownPage(panel, form({ brand_accent: "" })).accentMissing).toBe(true);
    expect(shownPage(panel, form({ brand_accent: "  " })).accentMissing).toBe(true);
    expect(shownPage(panel, form({ brand_accent: "#F07A2" })).accentMissing).toBe(true);
    expect(shownPage(panel, form({ brand_accent: " #f07a2e " })).accentMissing).toBe(false);
    expect(shownPage(panel, form({ config: page("theme"), brand_accent: "" })).accentMissing).toBe(false);
  });

  it("shows a group's page with the group's own brand over the panel's", () => {
    const logo = asset("logo-g3");
    const shown = shownPage(panel, form({ brand: "  Ours ", brand_accent: " #00aa11 " }), { logo });
    expect(shown.view).toEqual({ ...panel, brand: "Ours", logo, background: panel.background });
    expect(shown.draft).toEqual(form({ brand: "  Ours ", brand_accent: "#00aa11" }));
    expect(shown.accentMissing).toBe(false);
  });

  it("gives a group's page what it has not of its own from the panel: the name, the images and the colour", () => {
    const background = asset("background-g3");
    const shown = shownPage(panel, form({ brand: " ", brand_accent: "" }), { background });
    expect(shown.view).toEqual({ ...panel, brand: "Mikan VPN", background });
    expect(shown.draft).toEqual(form({ brand: " ", brand_accent: "#F07A2E" }));
    expect(shown.accentMissing).toBe(false);
  });

  it("asks a group's page for a colour when neither the group nor the panel has one", () => {
    expect(shownPage({ ...panel, brand_accent: "" }, form({ brand_accent: "" }), {}).accentMissing).toBe(true);
    expect(shownPage({ ...panel, brand_accent: "#F07A2" }, form({ brand_accent: " " }), {}).accentMissing).toBe(true);
    expect(shownPage({ ...panel, brand_accent: "" }, form({ config: page("theme"), brand_accent: "" }), {}).accentMissing).toBe(false);
  });

  it("leaves the page and the draft it is given as they were", () => {
    const draft = form({ brand: "Ours", brand_accent: "" });
    const before = structuredClone(draft);
    shownPage(panel, draft, { logo: asset("logo-g3") });
    expect(draft).toEqual(before);
    expect(panel).toEqual({ brand: "Mikan VPN", brand_accent: "#F07A2E", config: page("brand"), defaults: page("theme"), logo: asset("logo"), background: asset("background") });
  });
});
