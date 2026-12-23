import { describe, expect, it } from "vitest";
import { addonLinks } from "./nav";

const page = (iid: string, id: string, name: string, title: string) => ({ iid, page: id, name: { ru: name, en: `${name} en` }, title: { ru: title, en: `${title} en` } });

describe("the pages of addons in the menu", () => {
  it("are named by their addon, as a page may be called what a section of the panel is", () => {
    expect(addonLinks([page("tool", "settings", "Правила", "Настройки"), page("ref", "main", "Рефералы", "Платежи")])).toEqual([
      { iid: "tool", page: "settings", label: "Правила" },
      { iid: "ref", page: "main", label: "Рефералы" },
    ]);
  });

  it("are told apart by their own names where an addon has several", () => {
    expect(addonLinks([page("tool", "a", "Правила", "Список"), page("ref", "main", "Рефералы", "Обзор"), page("tool", "b", "Правила", "Журнал")]).map((l) => l.label)).toEqual(["Правила: Список", "Рефералы", "Правила: Журнал"]);
  });

  it("have a name whatever the addon gave", () => {
    expect(addonLinks([{ iid: "tool", page: "a", name: {}, title: {} }, { iid: "tool", page: "b", name: {}, title: { en: "Log" } }]).map((l) => l.label)).toEqual(["tool: a", "tool: Log"]);
  });
});
