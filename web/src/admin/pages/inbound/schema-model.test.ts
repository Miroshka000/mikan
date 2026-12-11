import { describe, expect, it } from "vitest";
import type { ProtocolSchema, SchemaField } from "../../../api/client";
import {
  boolFieldChecked,
  canGenerateFieldSecret,
  defaultFieldsForSchema,
  fieldsEqual,
  isFieldVisible,
  normalizeFieldsForPatch,
  normalizeFieldsForSubmit,
  parseStringList,
  schemaErrorPaths,
  selectFieldOptions,
  selectFieldValue,
} from "./schema-model";

const vlessSchema: ProtocolSchema = {
  type: "vless",
  title: "VLESS",
  network: "tcp",
  default_port: "443",
  secured: true,
  fields: [
    { key: "transport", kind: "select", required: true, default: "tcp", options: ["tcp", "xhttp", "ws", "grpc"] },
    { key: "security", kind: "select", required: true, default: "reality", options: ["reality", "tls"] },
    { key: "flow", kind: "select", options: ["", "xtls-rprx-vision"], when: { field: "transport", equals: "tcp" } },
    { key: "ws-path", kind: "string", when: { field: "transport", equals: "ws" } },
    {
      key: "reality-config",
      kind: "object",
      when: { field: "security", equals: "reality" },
      fields: [
        { key: "dest", kind: "string", default: "www.microsoft.com:443" },
        { key: "server-names", kind: "string_list" },
        { key: "max-time-difference", kind: "int" },
      ],
    },
  ],
};

const sudokuSchema: ProtocolSchema = {
  type: "sudoku",
  title: "Sudoku",
  network: "tcp",
  default_port: "7443",
  shared: true,
  fields: [
    { key: "key", kind: "secret" },
    { key: "padding-min", kind: "int", default: 2, min: 0 },
    { key: "enable-pure-downlink", kind: "bool", default: true },
  ],
};

describe("schema-model", () => {
  it("builds default fields and evaluates conditional visibility", () => {
    const def = defaultFieldsForSchema(vlessSchema);
    expect(def.transport).toBe("tcp");
    expect(def.security).toBe("reality");
    expect((def["reality-config"] as Record<string, unknown>).dest).toBe("www.microsoft.com:443");

    const wsField = vlessSchema.fields.find((f) => f.key === "ws-path")!;
    const flowField = vlessSchema.fields.find((f) => f.key === "flow")!;
    expect(isFieldVisible(flowField, def)).toBe(true);
    expect(isFieldVisible(wsField, def)).toBe(false);
    expect(isFieldVisible(wsField, { ...def, transport: "ws" })).toBe(true);
  });

  it("names the refusals the form shows under its fields: the ones drawn, not the hidden", () => {
    const def = defaultFieldsForSchema(vlessSchema);
    const omit = new Set(["reality-config.dest", "reality-config.server-names"]);
    const paths = schemaErrorPaths(vlessSchema, def, omit);
    expect(paths).toEqual(["transport", "fields.transport", "security", "fields.security", "flow", "fields.flow", "reality-config.max-time-difference", "fields.reality-config.max-time-difference"]);
    expect(schemaErrorPaths(vlessSchema, { ...def, transport: "ws" })).toContain("fields.ws-path");
  });

  it("forces security=tls for ws transport and normalizes lists/ints", () => {
    const out = normalizeFieldsForSubmit(vlessSchema, {
      transport: "ws",
      security: "reality",
      "ws-path": " /ws ",
    });
    expect(out).toEqual({
      transport: "ws",
      security: "tls",
      "ws-path": "/ws",
    });
  });

  it("preserves enable-pure-downlink=false when default is true", () => {
    const def = defaultFieldsForSchema(sudokuSchema);
    expect(normalizeFieldsForSubmit(sudokuSchema, def)).toEqual({ "padding-min": 2 });
    expect(normalizeFieldsForSubmit(sudokuSchema, { ...def, "enable-pure-downlink": false })).toEqual({
      "padding-min": 2,
      "enable-pure-downlink": false,
    });
  });

  it("parses comma-separated lists and compares nested objects stably", () => {
    expect(parseStringList("a, b, a , ")).toEqual(["a", "b"]);
    expect(fieldsEqual({ a: 1, b: { x: 2, y: 3 } }, { b: { y: 3, x: 2 }, a: 1 })).toBe(true);
  });

  it("takes a list field as the text typed so far, a trailing comma included", () => {
    // The form keeps the input's text while the admin types: the list is made on save.
    const typed = { transport: "tcp", security: "reality", "reality-config": { "server-names": "a.example, b.example, " } };
    const stored = { transport: "tcp", security: "reality", "reality-config": { "server-names": ["a.example", "b.example"] } };
    expect(normalizeFieldsForSubmit(vlessSchema, typed)).toEqual({
      transport: "tcp",
      security: "reality",
      "reality-config": { "server-names": ["a.example", "b.example"] },
    });
    expect(fieldsEqual(normalizeFieldsForSubmit(vlessSchema, typed), normalizeFieldsForSubmit(vlessSchema, stored))).toBe(true);
  });

  it("emits explicit cleared sentinels when editing previously set schema fields", () => {
    const extSchema: ProtocolSchema = {
      type: "testproto",
      title: "Test",
      network: "tcp",
      default_port: "443",
      fields: [
        { key: "path", kind: "string" },
        { key: "pad", kind: "int" },
        { key: "tfo", kind: "bool" },
        { key: "pure", kind: "bool", default: true },
        { key: "alpn", kind: "string_list" },
        {
          key: "nested",
          kind: "object",
          fields: [
            { key: "sni", kind: "string" },
            { key: "ttl", kind: "int" },
          ],
        },
      ],
    };
    const initial = {
      path: "/old",
      pad: 8,
      tfo: true,
      pure: false,
      alpn: ["h2"],
      nested: { sni: "a.example", ttl: 5 },
    };
    const cleared = {
      path: "",
      pad: "",
      tfo: false,
      pure: true,
      alpn: [],
      nested: { sni: "", ttl: "" },
    };
    expect(normalizeFieldsForPatch(extSchema, cleared, initial)).toEqual({
      path: "",
      pad: "",
      tfo: false,
      pure: true,
      alpn: [],
      nested: { sni: "", ttl: "" },
    });
  });

  it("preserves explicit zero for int fields with min=0 and emits empty reset when cleared", () => {
    const withZero = { ...defaultFieldsForSchema(sudokuSchema), "padding-min": "0" };
    expect(normalizeFieldsForSubmit(sudokuSchema, withZero)).toEqual({ "padding-min": 0 });
    expect(normalizeFieldsForPatch(sudokuSchema, withZero, {})).toEqual({ "padding-min": 0 });
    expect(normalizeFieldsForPatch(sudokuSchema, { ...withZero, "padding-min": "" }, withZero)).toEqual({ "padding-min": "" });
  });

  it("keeps an omitted sub-field out of a patch, also when it was the only value of its object", () => {
    const schema: ProtocolSchema = {
      type: "testproto",
      title: "Test",
      network: "tcp",
      default_port: "443",
      fields: [{ key: "outer", kind: "object", fields: [{ key: "inner", kind: "object", fields: [{ key: "sni", kind: "string" }] }] }],
    };
    const initial = { outer: { inner: { sni: "a.example" } } };
    const cleared = { outer: { inner: { sni: "" } } };
    expect(normalizeFieldsForPatch(schema, cleared, initial, new Set(["outer.inner.sni"]))).toEqual({});
    expect(normalizeFieldsForPatch(schema, cleared, initial)).toEqual(cleared);
  });
});

/** One field of every kind and a few odd ones, for what the form sends of each. */
const kindsSchema: ProtocolSchema = {
  type: "kinds",
  title: "Kinds",
  network: "tcp",
  default_port: "443",
  fields: [
    { key: "name", kind: "string" },
    { key: "note", kind: "text" },
    { key: "mode", kind: "select", options: ["a", "b"] },
    { key: "token", kind: "secret" },
    { key: "count", kind: "int" },
    { key: "pad", kind: "int", min: 0 },
    { key: "port", kind: "int", min: 1 },
    { key: "tfo", kind: "bool" },
    { key: "pure", kind: "bool", default: true },
    { key: "quoted", kind: "bool", default: "true" },
    { key: "alpn", kind: "string_list" },
    { key: "sized", kind: "object", fields: [{ key: "length", kind: "int" }] },
    {
      key: "tls",
      kind: "object",
      fields: [
        { key: "sni", kind: "string" },
        {
          key: "ech",
          kind: "object",
          fields: [
            { key: "ttl", kind: "int" },
            { key: "dest", kind: "string" },
          ],
        },
      ],
    },
    { key: "bare", kind: "object" },
    { key: "future", kind: "duration" },
  ],
};

/** What the form sends of the field with the key when it holds the value and the others are empty. */
const sent = (key: string, value: unknown, omitKeys?: ReadonlySet<string>) => normalizeFieldsForSubmit(kindsSchema, { [key]: value }, omitKeys)[key];

describe("what the form sends of each kind", () => {
  it("sends text trimmed, and nothing for blank text or a value that is not text", () => {
    for (const key of ["name", "note", "mode", "token"]) {
      expect(sent(key, "  a b  ")).toBe("a b");
      expect(sent(key, " \t ")).toBeUndefined();
      expect(sent(key, 5)).toBeUndefined();
      expect(sent(key, ["a"])).toBeUndefined();
    }
    expect(sent("mode", "c")).toBe("c");
  });

  it("sends an int as a number, and nothing for what is not a whole number", () => {
    expect(sent("count", 8)).toBe(8);
    expect(sent("count", " 8 ")).toBe(8);
    expect(sent("count", "-3")).toBe(-3);
    expect(sent("count", "")).toBeUndefined();
    expect(sent("count", "1.5")).toBeUndefined();
    expect(sent("count", 1.5)).toBeUndefined();
    expect(sent("count", "12px")).toBeUndefined();
    expect(sent("count", Number.NaN)).toBeUndefined();
  });

  it("sends 0 only for an int whose minimum is 0", () => {
    expect(sent("pad", 0)).toBe(0);
    expect(sent("pad", "0")).toBe(0);
    expect(sent("count", 0)).toBeUndefined();
    expect(sent("count", "0")).toBeUndefined();
    expect(sent("port", 0)).toBeUndefined();
    expect(sent("pad", "")).toBeUndefined();
    // Only the empty text means unset: Number reads a blank as 0.
    expect(sent("pad", " ")).toBe(0);
  });

  it("sends a bool only where it differs from the default", () => {
    expect(sent("tfo", true)).toBe(true);
    expect(sent("tfo", "on")).toBe(true);
    expect(sent("tfo", false)).toBeUndefined();
    expect(sent("pure", true)).toBeUndefined();
    expect(sent("pure", false)).toBe(false);
    expect(sent("pure", 0)).toBe(false);
    // Only a default of true itself makes a bool on by default, not the text "true".
    expect(sent("quoted", false)).toBeUndefined();
    expect(sent("quoted", true)).toBe(true);
  });

  it("sends a list of an array as it is, trimmed, and of typed text without repeats", () => {
    expect(sent("alpn", [" h2 ", "", "h2", 3])).toEqual(["h2", "h2", "3"]);
    expect(sent("alpn", "h2, http/1.1, h2, ")).toEqual(["h2", "http/1.1"]);
    expect(sent("alpn", [])).toBeUndefined();
    expect(sent("alpn", [" "])).toBeUndefined();
    expect(sent("alpn", " , ")).toBeUndefined();
    // Any other value is read as typed text.
    expect(sent("alpn", 5)).toEqual(["5"]);
  });

  it("sends the sub-fields of an object that hold a value, the omitted ones left out at any depth", () => {
    const tls = { sni: " a.example ", ech: { ttl: "5", dest: "" } };
    expect(sent("tls", tls)).toEqual({ sni: "a.example", ech: { ttl: 5 } });
    expect(sent("tls", tls, new Set(["tls.ech.ttl"]))).toEqual({ sni: "a.example" });
    expect(sent("tls", tls, new Set(["tls.sni", "ech.ttl", "ttl"]))).toEqual({ ech: { ttl: 5 } });
    expect(sent("tls", { sni: " ", ech: { dest: "" } })).toBeUndefined();
    expect(sent("tls", "a.example")).toBeUndefined();
    expect(sent("bare", { dest: "a.example" })).toBeUndefined();
    // Text is no object, though it has a length a sub-field could take.
    expect(sent("sized", { length: 3 })).toEqual({ length: 3 });
    expect(sent("sized", "abc")).toBeUndefined();
  });

  it("sends nothing for a kind it does not know or a field left null", () => {
    expect(sent("future", "5s")).toBeUndefined();
    const nulls = Object.fromEntries(kindsSchema.fields.map((f) => [f.key, null]));
    expect(normalizeFieldsForSubmit(kindsSchema, nulls)).toEqual({});
  });
});

describe("what the form shows of a field", () => {
  const security: SchemaField = { key: "security", kind: "select", options: ["reality", "tls"] };

  it("offers no REALITY for security while the transport is WebSocket", () => {
    expect(selectFieldOptions(security, { transport: "ws" })).toEqual(["tls"]);
    expect(selectFieldOptions({ ...security, options: ["", "reality", "tls"] }, { transport: "ws" })).toEqual(["", "tls"]);
    expect(selectFieldOptions(security, { transport: "tcp" })).toEqual(["reality", "tls"]);
    expect(selectFieldOptions(security, {})).toEqual(["reality", "tls"]);
    expect(selectFieldOptions({ ...security, key: "flow" }, { transport: "ws" })).toEqual(["reality", "tls"]);
    expect(selectFieldOptions({ key: "security", kind: "select" }, { transport: "ws" })).toEqual([]);
    expect(selectFieldOptions({ key: "flow", kind: "select" }, {})).toEqual([]);
  });

  it("shows a select's value, else its default, else the first option", () => {
    const mode: SchemaField = { key: "mode", kind: "select", options: ["a", "b"], default: "b" };
    expect(selectFieldValue(mode, "a", ["a", "b"])).toBe("a");
    expect(selectFieldValue(mode, "", ["a", "b"])).toBe("");
    expect(selectFieldValue(mode, undefined, ["a", "b"])).toBe("b");
    expect(selectFieldValue(mode, 1, ["a", "b"])).toBe("b");
    expect(selectFieldValue({ ...mode, default: "" }, undefined, ["a", "b"])).toBe("");
    expect(selectFieldValue({ ...mode, default: 1 }, undefined, ["a", "b"])).toBe("a");
    expect(selectFieldValue({ ...mode, default: undefined }, null, [])).toBe("");
  });

  it("shows a bool that is on by default as on until it is turned off", () => {
    const pure: SchemaField = { key: "pure", kind: "bool", default: true };
    const tfo: SchemaField = { key: "tfo", kind: "bool" };
    expect(boolFieldChecked(pure, undefined)).toBe(true);
    expect(boolFieldChecked(pure, null)).toBe(true);
    expect(boolFieldChecked(pure, false)).toBe(false);
    // Only false turns it off: the switch hands the form true or false.
    expect(boolFieldChecked(pure, 0)).toBe(true);
    expect(boolFieldChecked(tfo, undefined)).toBe(false);
    expect(boolFieldChecked(tfo, true)).toBe(true);
    expect(boolFieldChecked(tfo, "on")).toBe(true);
    expect(boolFieldChecked({ ...tfo, default: "true" }, undefined)).toBe(false);
  });

  it("offers to generate passwords and keys, not X25519 keys", () => {
    for (const key of ["password", "obfs-password", "key", "psk"]) expect(canGenerateFieldSecret(key)).toBe(true);
    for (const key of ["private-key", "decryption", "Password", ""]) expect(canGenerateFieldSecret(key)).toBe(false);
  });
});
