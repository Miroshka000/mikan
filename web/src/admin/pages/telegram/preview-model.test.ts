import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import { menuRows, withSamples } from "./preview-model";
import type { Config, MenuButton } from "./shared";

const button = (id: string, edit: Partial<MenuButton> = {}): MenuButton => ({ id, action: "sub", label: id, on: true, row: false, ...edit });

// The fields the menu reads; the rest of the bot's settings does not matter to it.
const config = (buttons: MenuButton[], edit: Partial<Config> = {}) => ({ buttons, mini_app: false, promo_button: false, ...edit }) as Config;

const APP_URL = "https://panel.example.com/tg/app";

/** The rows by the ids of their buttons. */
const ids = (rows: MenuButton[][]) => rows.map((r) => r.map((b) => b.id));

describe("withSamples", () => {
  it("puts each variable's sample in its place", () => {
    expect(withSamples("{name}, {brand} until {until}", { name: "Anna", brand: "VPN", until: "1 May" })).toBe("Anna, VPN until 1 May");
  });
  it("leaves a variable without a sample as it is, and puts an empty sample in too", () => {
    expect(withSamples("{nope} [{brand}]", { brand: "" })).toBe("{nope} []");
  });
  it("leaves alone braces around what is not a variable's name", () => {
    expect(withSamples("{a-b} {} { name }", { name: "Anna", "a-b": "x" })).toBe("{a-b} {} { name }");
  });
});

describe("menuRows", () => {
  it("puts each button in a row of its own unless it shares the row before", () => {
    expect(ids(menuRows(config([button("a"), button("b", { row: true }), button("c")]), APP_URL, true))).toEqual([["a", "b"], ["c"]]);
  });
  it("puts at most three buttons in a row", () => {
    const shared = ["b", "c", "d", "e"].map((id) => button(id, { row: true }));
    expect(ids(menuRows(config([button("a"), ...shared]), APP_URL, true))).toEqual([
      ["a", "b", "c"],
      ["d", "e"],
    ]);
  });
  it("starts a row with the first button, even one marked to share", () => {
    expect(ids(menuRows(config([button("a", { row: true })]), APP_URL, true))).toEqual([["a"]]);
  });
  it("leaves out a button that is off; one sharing a row after it joins the row before", () => {
    expect(ids(menuRows(config([button("a"), button("b", { on: false }), button("c", { row: true })]), APP_URL, true))).toEqual([["a", "c"]]);
  });
  it("shows support only with a support link", () => {
    const menu = config([button("help", { action: "support" }), button("site", { action: "url" })]);
    expect(ids(menuRows(menu, APP_URL, false))).toEqual([["site"]]);
    expect(ids(menuRows(menu, APP_URL, true))).toEqual([["help"], ["site"]]);
  });
  it("shows the Mini App's button only while the Mini App is on and has its address", () => {
    const app = [button("app", { action: "app" }), button("page", { action: "page" })];
    expect(ids(menuRows(config(app), APP_URL, true))).toEqual([["page"]]);
    expect(ids(menuRows(config(app, { mini_app: true }), "", true))).toEqual([["page"]]);
    expect(ids(menuRows(config(app, { mini_app: true }), APP_URL, true))).toEqual([["app"], ["page"]]);
  });
  it("adds the promo codes in a row of their own under the buttons while the Mini App is on", () => {
    const promo: MenuButton = { id: "promo", action: "app", label: t("telegram.promoLabel"), on: true, row: false };
    expect(menuRows(config([button("a")], { promo_button: true, mini_app: true }), APP_URL, true)).toEqual([[button("a")], [promo]]);
    expect(menuRows(config([], { promo_button: true, mini_app: true }), APP_URL, true)).toEqual([[promo]]);
  });
  it("adds no promo codes while they are off or the Mini App is not there", () => {
    expect(ids(menuRows(config([button("a")], { promo_button: false, mini_app: true }), APP_URL, true))).toEqual([["a"]]);
    expect(ids(menuRows(config([button("a")], { promo_button: true, mini_app: false }), APP_URL, true))).toEqual([["a"]]);
    expect(ids(menuRows(config([button("a")], { promo_button: true, mini_app: true }), "", true))).toEqual([["a"]]);
  });
  it("leaves the draft's buttons as they were", () => {
    const buttons = [button("a"), button("b", { row: true })];
    const menu = config(buttons, { promo_button: true, mini_app: true });
    menuRows(menu, APP_URL, true);
    expect(menu.buttons).toEqual([button("a"), button("b", { row: true })]);
    expect(menu.buttons).toBe(buttons);
  });
});
