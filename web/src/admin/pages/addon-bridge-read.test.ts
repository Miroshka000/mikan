import { describe, expect, it } from "vitest";
import { BRIDGE_LIMITS, BRIDGE_MESSAGES, type BridgeField, type BridgeMessage } from "../../gen/bridge";
import { CAPS, readFields, readHead, type TakenType } from "./addon-bridge-read";

/** A message of each type the table lets in, with every field it may have at once. */
const GOOD: { [T in TakenType]: Record<string, unknown> } = {
  rpc: { id: 1, method: "list_rules", params: { page: 1, tags: ["a", null, true] }, deadline_ms: 5000 },
  resize: { height: 640 },
  toast: { text: "Saved", kind: "error" },
  confirm: { id: "c-1", text: "Delete the rule?", title: "Rule", action: "Delete", danger: true },
  navigate: { id: 2, page: "settings" },
  copy: { id: 3, text: "line one\n\tline two\r\n" },
  download: { id: 4, name: "отчёт (1).csv", mime: "text/csv", text: "a;b\n1;2\n" },
  open_external: { id: 5, url: "https://t.me/mikan" },
};
const TAKEN = Object.keys(GOOD) as TakenType[];
const rules: Readonly<Record<string, BridgeMessage>> = BRIDGE_MESSAGES;

/** What the reader makes of a message, as it comes through a channel: a copy, not the page's own objects. */
function read(data: unknown) {
  const head = readHead(structuredClone(data));
  if (!head) return "dropped";
  const fields = readFields(head, structuredClone(data) as Record<string, unknown>);
  return typeof fields === "string" ? fields : { type: head.type, id: head.id, fields };
}
const message = (type: string, change: Record<string, unknown> = {}) => ({ type, ...GOOD[type as TakenType], ...change });

/** Values no field of the type takes. */
function misfits(f: BridgeField): unknown[] {
  const others: Record<BridgeField["type"], unknown[]> = {
    string: [7, true, ["x"], { toString: "x" }, new Date(0), null],
    integer: ["300", 300.5, NaN, Infinity, -Infinity, 2 ** 53, 300n, [300], null],
    boolean: ["true", 1, 0, null, {}],
    enum: ["", "OK", "constructor", "__proto__", ["ok"], 0, null],
    json: [1n, new Date(0), new Map(), new Set(), /x/, new Uint8Array(2), new ArrayBuffer(2), new Error("x"), NaN, Infinity],
    bytes: ["bytes", [1, 2], new Uint8Array(4), { byteLength: 4 }, null],
  };
  const out = [...others[f.type]];
  if (f.type === "integer") out.push(f.min! - 1, f.max! + 1);
  if (f.type === "string" && f.min) out.push("");
  return out;
}

/** A value just over a field's max. */
function tooLong(f: BridgeField): unknown {
  switch (f.type) {
    case "string":
      return "x".repeat(f.max! + 1);
    case "json":
      return "x".repeat(f.max!); // the quotes are over it
    case "bytes":
      return new ArrayBuffer(f.max! + 1);
    default:
      return undefined;
  }
}

describe("what the panel takes of an addon's page", () => {
  it("is every message of the open phase and of this shell, and nothing else of the table", () => {
    expect([...CAPS].sort()).toEqual([...TAKEN].sort());
    for (const [type, rule] of Object.entries(rules)) {
      const open = rule.phase === 1 && rule.shells.includes("admin_page");
      expect(CAPS.includes(type as TakenType), type).toBe(open);
      if (!open) expect(read({ type, id: 1, payment: 1, kind: "qr", user: 1 }), type).toBe("unsupported");
    }
  });

  it("reads a good message as it is, without what the table has no field for", () => {
    for (const type of TAKEN) {
      const { id, ...fields } = GOOD[type];
      expect(read(message(type, { extra: "x", caller: { role: "owner" }, page_id: 7 })), type).toEqual({ type, id: rules[type]!.answered ? id : undefined, fields });
    }
  });

  it("reads a message with nothing but its required fields", () => {
    expect(read({ type: "rpc", id: 0, method: "x" })).toMatchObject({ fields: { method: "x" } });
    expect(read({ type: "confirm", id: "a", text: "?" })).toMatchObject({ fields: { text: "?" } });
    expect(read({ type: "toast", text: "x" })).toMatchObject({ fields: { text: "x" } });
    expect(read({ type: "navigate", id: 1, screen: "users" })).toMatchObject({ fields: { screen: "users" } });
  });

  it("is no message of another way, of no type or of a type the object itself has", () => {
    for (const type of ["init", "update", "rpc.result", "confirm.result", "RPC", "rpc ", "constructor", "__proto__", "toString", "hasOwnProperty", "valueOf"]) {
      expect(read({ ...GOOD.rpc, type }), type).toBe("unsupported");
    }
    for (const type of [undefined, null, "", 1, ["rpc"], { type: "rpc" }, "x".repeat(65)]) expect(read({ ...GOOD.rpc, type })).toBe("dropped");
    for (const data of [undefined, null, 0, "rpc", ["rpc"], [message("rpc")], new Map([["type", "rpc"]]), new Date(0), new ArrayBuffer(8)]) expect(read(data)).toBe("dropped");
  });

  it("is nothing it could not answer: a message that is answered comes with an id of the table's form", () => {
    for (const type of TAKEN.filter((t) => rules[t]!.answered)) {
      for (const id of [undefined, null, "", -1, 1.5, NaN, 2 ** 53, 1n, true, {}, [1], "x".repeat(BRIDGE_LIMITS.idLength + 1)]) expect(read(message(type, { id })), `${type} ${String(id)}`).toBe("dropped");
      for (const id of [0, 1, 2 ** 53 - 1, "a", "x".repeat(BRIDGE_LIMITS.idLength), "номер 1"]) expect(read(message(type, { id })), `${type} ${String(id)}`).toMatchObject({ id });
    }
    expect(read({ type: "intent" })).toBe("dropped");
  });
});

describe("a field of a message", () => {
  for (const type of TAKEN) {
    for (const [name, field] of Object.entries(rules[type]!.fields)) {
      // The other field of one_of is away, or the two of them would refuse the message by themselves.
      const { oneOf } = rules[type]!;
      const alone = Object.fromEntries(oneOf.includes(name) ? oneOf.filter((other) => other !== name).map((other) => [other, undefined]) : []);

      it(`${type}.${name} is a ${field.type} of the table and no other value`, () => {
        misfits(field).forEach((value, i) => expect(read(message(type, { ...alone, [name]: value })), `value ${i} (${typeof value})`).toBe("bad_message"));
        const long = tooLong(field);
        if (long !== undefined) expect(read(message(type, { ...alone, [name]: long }))).toBe("body_too_large");
      });

      it(`${type}.${name} is ${field.required ? "there" : "there or not"}`, () => {
        const without = read(message(type, { [name]: undefined }));
        const only = rules[type]!.oneOf.includes(name) && name in GOOD[type];
        if (field.required || only) expect(without).toBe("bad_message");
        else expect(without).toMatchObject({ type });
      });
    }
  }

  it("keeps to its pattern over the whole value", () => {
    for (const method of ["a b", "../x", "a/b", "метод", "a\n", "a\0", "x".repeat(65)]) expect(read(message("rpc", { method })), method).not.toHaveProperty("fields");
    for (const text of ["\u001b[201~rm -rf /\n", "a\0b", "a\u0008", "a\u009b2J", "a\u007f"]) expect(read(message("copy", { text })), JSON.stringify(text)).toBe("bad_message");
    for (const name of [".csv", "../../etc/x.csv", "a/b.csv", "a\\b.csv", "a\u202evsc.csv", "a:b.csv", " a.csv", "-a.csv", "a\n.csv", "a%2f.csv"]) expect(read(message("download", { name })), JSON.stringify(name)).toBe("bad_message");
  });

  it("is one of the two where the message takes only one", () => {
    expect(read(message("navigate", { screen: "users" }))).toBe("bad_message");
    expect(read(message("navigate", { page: undefined }))).toBe("bad_message");
    expect(read(message("download", { bytes: new ArrayBuffer(8) }))).toBe("bad_message");
    expect(read(message("download", { text: undefined }))).toBe("bad_message");
  });
});

describe("the params of a call", () => {
  const params = (value: unknown) => read(message("rpc", { params: value }));

  it("are any JSON", () => {
    for (const value of [null, 0, "", false, [], {}, [[[]]], { a: { b: [1, "x", null] } }, { gone: undefined }, JSON.parse('{"__proto__": {"admin": true}, "constructor": 1}') as object]) {
      expect(params(value)).toMatchObject({ type: "rpc" });
    }
  });

  it("are read to their end, however they are built, and never past the limit", () => {
    const max = BRIDGE_MESSAGES.rpc.fields.params.max;
    // An array that claims a length it has no items for: read item by item it would take minutes.
    const hollow: unknown[] = [];
    hollow.length = 2 ** 32 - 1;
    // One small object many times over: a thousand million of them as text.
    let bomb: unknown = "x";
    for (let i = 0; i < 9; i++) bomb = Array.from({ length: 10 }, () => bomb);
    // One object with a long name in it, many times over.
    const wide = { ["k".repeat(100_000)]: 0 };
    const loop: Record<string, unknown> = {};
    loop.self = loop;
    let deep: unknown = 0;
    for (let i = 0; i < 1000; i++) deep = [deep];
    const started = performance.now();
    expect(params(hollow)).toBe("body_too_large");
    expect(params(bomb)).toBe("body_too_large");
    expect(params({ ["k".repeat(max)]: 1 })).toBe("body_too_large");
    expect(params(Array.from({ length: 10_000 }, () => wide))).toBe("body_too_large");
    expect(params(loop)).toBe("bad_message");
    expect(params(deep)).toBe("bad_message");
    expect(performance.now() - started).toBeLessThan(2000);
  });

  it("are counted as the bytes of their text", () => {
    const max = BRIDGE_MESSAGES.rpc.fields.params.max;
    expect(params("x".repeat(max - 2))).toMatchObject({ type: "rpc" });
    expect(params("я".repeat(max / 2 - 1))).toMatchObject({ type: "rpc" });
    expect(params("я".repeat(max / 2))).toBe("body_too_large");
    expect(params("\u0001".repeat(Math.ceil(max / 6)))).toBe("body_too_large");
  });
});
