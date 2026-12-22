// What an addon's page says over the bridge, read by the table of spec/addons/bridge.yaml (§8.6).
// The page is somebody else's code: a message is whatever a structured clone carries, an object
// under itself or an array of four thousand million holes too, until it has passed here. A message
// is read in two steps, so that one the bridge is not to take anyway costs it nothing: the head
// first, then the fields.
import { BRIDGE_LIMITS, BRIDGE_MESSAGES, type BridgeErrorCode, type BridgeField, type BridgeMessage, type BridgeRequests } from "../../gen/bridge";

/** The phase of the release plan this panel has open, as spec.OpenPhase of the server. */
const OPEN_PHASE = 1;
/** The shell of bridge.yaml an addon's page in the admin panel is in. */
const SHELL = "admin_page";

type Table = typeof BRIDGE_MESSAGES;
/** The messages this shell takes. */
export type TakenType = { [T in keyof Table]: Table[T]["phase"] extends typeof OPEN_PHASE ? (typeof SHELL extends Table[T]["shells"][number] ? T : never) : never }[keyof Table];

// By a Map, so that a type an object has by itself ("constructor") is none of the table's.
const TAKEN = new Map<string, BridgeMessage>(Object.entries<BridgeMessage>(BRIDGE_MESSAGES).filter(([, m]) => m.phase <= OPEN_PHASE && m.shells.includes(SHELL)));

/** caps of init: the messages this shell takes. */
export const CAPS = [...TAKEN.keys()] as TakenType[];

/** An id the page gave a message: it gets the answer by it. */
export type BridgeId = string | number;

/** What a message is: rule is the table's, none for a message this shell does not take. id is there when the message is answered. */
export type Head = { type: string; id?: BridgeId; rule?: BridgeMessage };

/** The longest type worth an answer: the answer repeats it. */
const TYPE_MAX = 64;

/** The head of a message, undefined for one there is no way to answer: no object, no type, no id where one is due. */
export function readHead(data: unknown): Head | undefined {
  if (!isPlain(data)) return undefined;
  const type = own(data, "type");
  if (typeof type !== "string" || type === "" || type.length > TYPE_MAX) return undefined;
  const rule = TAKEN.get(type);
  if (rule && !rule.answered) return { type, rule };
  const id = own(data, "id");
  return isId(id) ? { type, id, rule } : undefined;
}

/** The fields of a message by its rule, or why it is not taken. What the table has no field for is left out. */
export function readFields(head: Head, data: Record<string, unknown>): Record<string, unknown> | BridgeErrorCode {
  if (!head.rule) return "unsupported";
  const fields: Record<string, unknown> = {};
  for (const [name, field] of Object.entries(head.rule.fields)) {
    const value = own(data, name);
    if (value === undefined) {
      if (field.required) return "bad_message";
      continue;
    }
    const code = misfit(field, value);
    if (code) return code;
    fields[name] = value;
  }
  const { oneOf } = head.rule;
  if (oneOf.length > 0 && oneOf.filter((name) => name in fields).length !== 1) return "bad_message";
  return fields;
}

/** The fields readFields gave for a message of type T. */
export type FieldsOf<T extends TakenType> = BridgeRequests[T];

function isPlain(v: unknown): v is Record<string, unknown> {
  if (typeof v !== "object" || v === null) return false;
  const proto: unknown = Object.getPrototypeOf(v);
  return proto === Object.prototype || proto === null;
}

/** What the object itself has under a name: never what every object has. */
function own(o: Record<string, unknown>, name: string): unknown {
  return Object.hasOwn(o, name) ? o[name] : undefined;
}

function isId(v: unknown): v is BridgeId {
  return typeof v === "string" ? v !== "" && v.length <= BRIDGE_LIMITS.idLength : Number.isSafeInteger(v) && (v as number) >= 0;
}

const patterns = new Map<string, RegExp>();

function matches(pattern: string, value: string): boolean {
  let re = patterns.get(pattern);
  if (!re) patterns.set(pattern, (re = new RegExp(pattern, "u")));
  return re.test(value);
}

/** Why a value is none of the field's; undefined: it is one. */
function misfit(f: BridgeField, value: unknown): BridgeErrorCode | undefined {
  const { min = 0, max = Infinity } = f;
  const measured = (length: number) => (length > max ? "body_too_large" : length < min ? "bad_message" : undefined);
  const fits = (ok: boolean) => (ok ? undefined : "bad_message");
  switch (f.type) {
    case "string":
      if (typeof value !== "string") return "bad_message";
      return measured(value.length) ?? fits(!f.pattern || matches(f.pattern, value));
    case "integer":
      return fits(Number.isSafeInteger(value) && (value as number) >= min && (value as number) <= max);
    case "boolean":
      return fits(typeof value === "boolean");
    case "enum":
      return fits(typeof value === "string" && !!f.values?.includes(value));
    case "bytes":
      return value instanceof ArrayBuffer ? measured(value.byteLength) : "bad_message";
    case "json":
      return jsonMisfit(value, max);
  }
}

/** How deep a JSON value may nest. */
const JSON_DEPTH = 64;

/**
 * Why value is no JSON of at most max bytes; undefined: it is. The walk counts what the text
 * cannot be shorter than and stops there: as text, an object named many times over or an array of
 * holes may be endless.
 */
function jsonMisfit(root: unknown, max: number): BridgeErrorCode | undefined {
  let size = 0;
  const left: [value: unknown, depth: number][] = [[root, 0]];
  for (let next = left.pop(); next; next = left.pop()) {
    const [value, depth] = next;
    if (depth > JSON_DEPTH || !isJSONNode(value)) return "bad_message";
    size += ownLength(value);
    if (size > max) return "body_too_large";
    if (typeof value === "object" && value !== null) for (const item of Object.values(value)) left.push([item, depth + 1]);
  }
  return new TextEncoder().encode(JSON.stringify(root)).length > max ? "body_too_large" : undefined;
}

/** Whether JSON has such a value, whatever is in it. An undefined member is no member, as JSON.stringify has it. */
function isJSONNode(v: unknown): boolean {
  if (typeof v === "number") return Number.isFinite(v);
  return v === undefined || v === null || typeof v === "string" || typeof v === "boolean" || Array.isArray(v) || isPlain(v);
}

/** What a value adds to the text by itself, at the least: an array has a comma for a hole too. */
function ownLength(v: unknown): number {
  if (typeof v === "string") return v.length + 2;
  if (Array.isArray(v)) return v.length + 1;
  if (typeof v !== "object" || v === null) return 1;
  return Object.keys(v).reduce((sum, key) => sum + key.length + 1, 1);
}
