import { describe, expect, it } from "vitest";
import { coreName, type Head, type Saved, type View } from "./model";
import { saveDisabled, textChanged, textStart, type TextFields } from "./text-editor-model";

const head = (id: number, core: Head["core"], def = false) => ({ id, core, kind: "text", name: `t${id}`, default: def, size: 0, updated_at: "", rules: [] }) as Head;
const view = (...templates: Head[]): View => ({ templates, max: 10, max_size: 65536 });
/** A saved template of text, without the routing that plays no part here. */
const saved = { id: 7, core: "singbox", kind: "text", name: "Мой sing-box", body: '{"log":{}}', default: true, hidden: false, rules: [], size: 10, updated_at: "" } as unknown as Saved;

describe("textStart", () => {
  it("names a new template after its core and makes it the default of a core with none", () => {
    expect(textStart(view(), "singbox")).toEqual({ body: "", name: coreName("singbox"), def: true });
    expect(textStart(view(head(1, "singbox", true)), "singbox").def).toBe(false);
    expect(textStart(view(head(1, "singbox")), "singbox").def).toBe(true);
    expect(textStart(view(head(1, "mihomo", true)), "singbox").def).toBe(true);
  });

  it("starts a saved template as it was saved", () => {
    expect(textStart(view(), "singbox", saved)).toEqual({ body: '{"log":{}}', name: "Мой sing-box", def: true });
    expect(textStart(view(), "singbox", { ...saved, default: false }).def).toBe(false);
    expect(textStart(view(head(7, "singbox", true)), "singbox", saved).def).toBe(true);
  });

  it("takes each field of the start it is given over the saved template's", () => {
    expect(textStart(view(), "mihomo", saved, { text: "rules: []", name: "Простой", def: false, fromSimple: true })).toEqual({ body: "rules: []", name: "Простой", def: false });
    expect(textStart(view(), "mihomo", saved, { text: "" })).toEqual({ body: "", name: "Мой sing-box", def: true });
    expect(textStart(view(), "xray", undefined, { text: "{}", name: "" })).toEqual({ body: "{}", name: "", def: true });
    expect(textStart(view(head(1, "xray", true)), "xray", undefined, { text: "{}" })).toEqual({ body: "{}", name: coreName("xray"), def: false });
  });
});

describe("textChanged", () => {
  const first: TextFields = { body: "a: 1", name: "Шаблон", def: false };

  it("is a field unlike the one the editor started with", () => {
    expect(textChanged({ ...first }, first, false, false)).toBe(false);
    expect(textChanged({ ...first, name: "Шаблон 2" }, first, false, false)).toBe(true);
    expect(textChanged({ ...first, name: "Шаблон " }, first, false, false)).toBe(true);
    expect(textChanged({ ...first, def: true }, first, false, false)).toBe(true);
    expect(textChanged({ ...first, body: "a: 2" }, first, false, false)).toBe(true);
  });

  it("is always a simple template opened as text", () => {
    expect(textChanged({ ...first }, first, true, false)).toBe(true);
  });

  it("leaves out the text of a hidden template", () => {
    expect(textChanged({ ...first, body: "" }, first, false, true)).toBe(false);
    expect(textChanged({ ...first, body: "", name: "Шаблон 2" }, first, false, true)).toBe(true);
  });
});

describe("saveDisabled", () => {
  const fields: TextFields = { body: "a: 1", name: "Шаблон", def: false };

  it("keeps a saved template with nothing changed from saving", () => {
    expect(saveDisabled(fields, true, false, false)).toBe(true);
    expect(saveDisabled(fields, true, true, false)).toBe(false);
  });

  it("lets a new template be saved as it opened", () => {
    expect(saveDisabled(fields, false, false, false)).toBe(false);
  });

  it("wants a name and, where it is shown, a text", () => {
    expect(saveDisabled({ ...fields, name: "  " }, false, true, false)).toBe(true);
    expect(saveDisabled({ ...fields, body: " \n" }, false, true, false)).toBe(true);
    expect(saveDisabled({ ...fields, body: "" }, true, true, true)).toBe(false);
    expect(saveDisabled({ ...fields, name: "" }, true, true, true)).toBe(true);
  });
});
