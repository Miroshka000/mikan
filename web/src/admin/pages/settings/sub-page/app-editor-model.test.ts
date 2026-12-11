import { describe, expect, it } from "vitest";
import { t } from "../../../../i18n";
import type { CatalogApp } from "../../../../sub/apps";
import { appChanged, downloadsUntranslated, iconError } from "./app-editor-model";

const store = { kind: "appstore", url: "https://apps.example.com/happ" } as const;
const mirror = { kind: "mirror", url: "https://files.example.com/happ.apk", label: "Наш сервер" } as const;
const happ: CatalogApp = { id: "happ", name: "Happ", family: "xray", own: false, icon: { kind: "letter" }, link: "happ://add/{url}", crypt: false, note: "", downloads: [store], doc: 3 };
const letter = { kind: "letter" } as const;

describe("appChanged", () => {
  it("is false for the app as saved", () => {
    expect(appChanged(happ, letter, letter, { downloads: [store], doc: 3 })).toBe(false);
  });

  it("is a new icon, instruction or set of buttons", () => {
    expect(appChanged(happ, letter, { kind: "emoji", emoji: "🚀" }, { downloads: [store], doc: 3 })).toBe(true);
    expect(appChanged(happ, { kind: "image" }, letter, { downloads: [store], doc: 3 })).toBe(true);
    expect(appChanged(happ, letter, letter, { downloads: [store], doc: 0 })).toBe(true);
    expect(appChanged(happ, letter, letter, { downloads: [store, mirror], doc: 3 })).toBe(true);
    expect(appChanged(happ, letter, letter, { downloads: [], doc: 3 })).toBe(true);
    expect(appChanged(happ, letter, letter, { downloads: [mirror, store], doc: 3 })).toBe(true);
  });

  it("compares as the server keeps them: trimmed, the letter as no icon, no empty label", () => {
    expect(appChanged(happ, { kind: "emoji", emoji: "🚀" }, { kind: "emoji", emoji: " 🚀 " }, { downloads: [store], doc: 3 })).toBe(false);
    expect(appChanged(happ, letter, { kind: "letter", emoji: "x" }, { downloads: [store], doc: 3 })).toBe(false);
    expect(appChanged(happ, { kind: "image" }, { kind: "image", emoji: "x" }, { downloads: [store], doc: 3 })).toBe(false);
    expect(appChanged(happ, letter, letter, { downloads: [{ kind: "appstore", url: ` ${store.url} `, label: "  " }], doc: 3 })).toBe(false);
    expect(appChanged({ ...happ, downloads: [{ ...store, label: " " }] }, letter, letter, { downloads: [store], doc: 3 })).toBe(false);
  });
});

describe("downloadsUntranslated", () => {
  const translated = { ...mirror, i18n: { en: { label: "Our server" } } };

  it("is a button of the admin's with no translation of its text into the language", () => {
    expect(downloadsUntranslated([store, mirror], [store], "en")).toBe(true);
    expect(downloadsUntranslated([store, translated], [store], "en")).toBe(false);
    expect(downloadsUntranslated([store, translated], [store], "ru")).toBe(true);
  });

  it("is never the texts themselves", () => {
    expect(downloadsUntranslated([store, mirror], [store], "")).toBe(false);
  });

  it("is never the built-in buttons, compared as the server keeps them", () => {
    expect(downloadsUntranslated([mirror], [mirror], "en")).toBe(false);
    expect(downloadsUntranslated([{ ...mirror, url: ` ${mirror.url} `, label: ` ${mirror.label} ` }], [mirror], "en")).toBe(false);
    expect(downloadsUntranslated([mirror], [{ ...mirror, i18n: { en: { label: " " } } }], "en")).toBe(false);
  });

  it("is never a button named by its kind", () => {
    expect(downloadsUntranslated([store], [], "en")).toBe(false);
    expect(downloadsUntranslated([{ kind: "link", url: "https://beta.example", label: "  " }], [], "en")).toBe(false);
  });
});

describe("iconError", () => {
  const missing = t("settings.page.appIconMissing");

  it("says first that an image icon has no picture, once a save was tried", () => {
    expect(iconError(true, false, "too big", { "icon.emoji": "emoji", "icon.kind": "kind" })).toBe(missing);
    expect(iconError(false, false, "", {})).toBeUndefined();
    expect(iconError(true, true, "", {})).toBeUndefined();
  });

  it("then why the picture was refused, then the API's error of the emoji, then of the kind", () => {
    expect(iconError(false, false, "too big", { "icon.emoji": "emoji" })).toBe("too big");
    expect(iconError(true, true, "too big", { "icon.emoji": "emoji" })).toBe("too big");
    expect(iconError(true, true, "", { "icon.emoji": "emoji", "icon.kind": "kind" })).toBe("emoji");
    expect(iconError(true, true, "", { "icon.emoji": "", "icon.kind": "kind" })).toBe("kind");
    expect(iconError(true, true, "", { "presets.happ.icon.kind": "other" })).toBeUndefined();
  });
});
