import { describe, expect, it } from "vitest";
import type { NodeProfile, ProfileItem, ProtocolSchema } from "../../../api/client";
import { draftItems, itemBody, newDraftItem, type DraftItem } from "./profiles-drawer-model";

const profile = (items: ProfileItem[]): NodeProfile => ({ id: 3, name: "EU", description: "", items, created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-01T00:00:00Z" });

/** A schema type whose path shows only over WebSocket. */
const trojan: ProtocolSchema = {
  type: "trojan",
  title: "Trojan",
  network: "tcp",
  default_port: "443",
  fields: [
    { key: "transport", kind: "select", default: "tcp", options: ["tcp", "ws"] },
    { key: "ws-path", kind: "string", when: { field: "transport", equals: "ws" } },
    { key: "sni", kind: "string" },
  ],
};

/** A protocol in the form: the default preset, nothing typed, `over` changed. */
const draft = (over: Partial<DraftItem> = {}): DraftItem => ({ kind: "preset", preset: "vless_reality_xhttp", type: "vless", fields: {}, port: "", displayName: "", ...over });

/** A protocol as the profile keeps it, with keys the form does not edit. */
const loaded: ProfileItem = {
  preset: "custom",
  type: "vless",
  fields: { flow: "xtls-rprx-vision" },
  config: '{"inbounds":[]}',
  port: "443",
  display_name: "Old",
  dest: "www.example.com:443",
  tags: ["eu"],
};

describe("a profile's protocols in the form", () => {
  it("starts a new profile, and one without protocols, with the default preset", () => {
    expect(draftItems()).toEqual([draft()]);
    expect(draftItems(profile([]))).toEqual([draft()]);
  });

  it("takes an item with a type and no preset for a schema, any other for a preset", () => {
    const items: ProfileItem[] = [{ type: "trojan" }, { preset: "trojan_ws", type: "trojan" }, { preset: "", type: "trojan" }, { type: "" }, {}];
    expect(draftItems(profile(items)).map((d) => d.kind)).toEqual(["schema", "preset", "schema", "preset", "preset"]);
  });

  it("fills only what an item lacks and keeps the item and its fields themselves", () => {
    const fields = { sni: "a.example.com" };
    const item: ProfileItem = { preset: "", type: "", fields, port: "8443", display_name: "NL", tags: ["eu"] };
    const [d] = draftItems(profile([item]));
    expect(d).toEqual({ kind: "preset", preset: "", type: "", fields, port: "8443", displayName: "NL", raw: item });
    expect(d?.fields).toBe(fields);
    expect(d?.raw).toBe(item);
    expect(draftItems(profile([{}]))).toEqual([draft({ raw: {} })]);
  });

  it("adds a protocol of the first preset and schema type offered, the default ones before they load", () => {
    expect(newDraftItem([{ id: "trojan_ws" }, { id: "hy2" }], [{ type: "trojan" }, { type: "vless" }])).toEqual(draft({ preset: "trojan_ws", type: "trojan" }));
    expect(newDraftItem([], [])).toEqual(draft());
    expect(newDraftItem([{ id: "" }], [{ type: "" }])).toEqual(draft({ preset: "", type: "" }));
  });
});

describe("what Save sends for a protocol", () => {
  it("sends a preset by its name with the keys of the item it was loaded from the form does not edit", () => {
    expect(itemBody(draft({ preset: "trojan_ws", raw: loaded }), [trojan])).toEqual({ preset: "trojan_ws", dest: "www.example.com:443", tags: ["eu"] });
  });

  it("keeps the config for the custom preset alone", () => {
    expect(itemBody(draft({ preset: "custom", raw: loaded }), undefined)).toEqual({ preset: "custom", config: '{"inbounds":[]}', dest: "www.example.com:443", tags: ["eu"] });
  });

  it("sends the port and the name trimmed, and neither when left empty", () => {
    expect(itemBody(draft({ port: " 8443 ", displayName: " NL ", raw: loaded }), undefined)).toMatchObject({ port: "8443", display_name: "NL" });
    const blank = itemBody(draft({ port: "  ", displayName: "", raw: loaded }), undefined);
    expect(blank).not.toHaveProperty("port");
    expect(blank).not.toHaveProperty("display_name");
  });

  it("sends a schema type with its fields as the schema takes them, without a preset or a config", () => {
    const fields = { transport: "tcp", "ws-path": "/hidden", sni: " a.example.com ", extra: 1 };
    expect(itemBody(draft({ kind: "schema", type: "trojan", fields, raw: loaded }), [trojan])).toEqual({
      type: "trojan",
      fields: { transport: "tcp", sni: "a.example.com" },
      dest: "www.example.com:443",
      tags: ["eu"],
    });
  });

  it("sends the fields as they are while the type has no schema here", () => {
    const fields = { sni: " a.example.com " };
    expect(itemBody(draft({ kind: "schema", type: "trojan", fields }), undefined).fields).toBe(fields);
    expect(itemBody(draft({ kind: "schema", type: "tuic", fields }), [trojan]).fields).toBe(fields);
  });

  it("starts from nothing for a protocol added in the form and leaves the loaded item as it was", () => {
    expect(itemBody(draft(), [trojan])).toEqual({ preset: "vless_reality_xhttp" });
    const before = structuredClone(loaded);
    itemBody(draft({ kind: "schema", type: "trojan", raw: loaded }), [trojan]);
    itemBody(draft({ raw: loaded }), [trojan]);
    expect(loaded).toEqual(before);
  });
});
