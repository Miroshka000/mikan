import { describe, expect, it } from "vitest";
import type { ProtocolSchema } from "../../../api/client";
import { defaultFieldsForSchema, fieldsEqual, isFieldVisible, normalizeFieldsForPatch, normalizeFieldsForSubmit, parseStringList, schemaErrorPaths } from "./schema-model";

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
});
