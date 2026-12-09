/**
 * The admin's own rules as rows: a rule is a type, a value, a target and no-resolve, a logic
 * rule (AND, OR, NOT) its conditions of one level under one target, a line of the text a row.
 * The text is what is saved; the rows are made of it and give it back line for line, so the
 * text view and the rows view can take turns. A comment ("#") stays a row of its own, a line
 * the rows cannot show (a logic rule in a logic rule, a type they do not list) stays as it is
 * written, blank lines go.
 */

import { idleOwn } from "../../../../lib/local-node";

/** The types the panel takes (routing.ParseRules), the most used first. */
export const RULE_TYPES = [
  "DOMAIN-SUFFIX",
  "DOMAIN",
  "DOMAIN-KEYWORD",
  "GEOSITE",
  "GEOIP",
  "IP-CIDR",
  "IP-CIDR6",
  "PROCESS-NAME",
  "PROCESS-PATH",
  "DST-PORT",
  "SRC-PORT",
  "NETWORK",
  "SRC-IP-CIDR",
  "IP-SUFFIX",
  "IP-ASN",
  "SRC-GEOIP",
  "DOMAIN-WILDCARD",
  "DOMAIN-REGEX",
] as const;

/** The logic rules of mihomo: AND and OR of two conditions or more, NOT of one. */
export const LOGIC_OPS = ["AND", "OR", "NOT"] as const;
export type LogicOp = (typeof LOGIC_OPS)[number];

/** The types that resolve a name to match unless told no-resolve (routing's noResolve). */
const RESOLVING = new Set(["GEOIP", "IP-CIDR", "IP-CIDR6", "IP-SUFFIX", "IP-ASN"]);

/** Whether a rule of type takes no-resolve. */
export const takesNoResolve = (type: string) => RESOLVING.has(type);

/** A condition: a plain rule's, or one of a logic rule's. */
export type Cond = { type: string; value: string; noResolve: boolean };

type Base = { key: string };
export type RuleLine = Base & Cond & { kind: "rule"; target: string };
/** A logic rule of one level. While it is edited an AND or an OR may have one condition: its
 * line is that condition's plain rule then, as AND of one is. */
export type LogicLine = Base & { kind: "logic"; op: LogicOp; conds: Cond[]; target: string };
type CommentLine = Base & { kind: "comment"; text: string };
type RawLine = Base & { kind: "raw"; text: string };
export type RuleRow = RuleLine | LogicLine | CommentLine | RawLine;

let last = 0;
/** A key no other row of the page has: the rows are put in order by it. */
const rowKey = () => `rule-${++last}`;

/** The condition of "TYPE,VALUE[,no-resolve]", or null for one the rows cannot show. */
function condOf(text: string): Cond | null {
  const f = text.split(",").map((x) => x.trim());
  if (f.length < 2 || f.length > 3) return null;
  const type = f[0]!.toUpperCase();
  if (!(RULE_TYPES as readonly string[]).includes(type)) return null;
  if (f.length === 3 && (f[2]!.toLowerCase() !== "no-resolve" || !takesNoResolve(type))) return null;
  return { type, value: f[1]!, noResolve: f.length === 3 };
}

/** The rule a line is, or null for a line that is no rule of a known type with three or four fields. */
function ruleOf(line: string): Omit<RuleLine, "key"> | null {
  const f = line.split(",").map((x) => x.trim());
  if (f.length < 3 || f.length > 4) return null;
  const cond = condOf([f[0], f[1], ...f.slice(3)].join(","));
  return cond ? { kind: "rule", ...cond, target: f[2]! } : null;
}

/** Where the bracket s starts with closes, the brackets between counted as mihomo counts them; -1 for none. */
function closing(s: string): number {
  if (!s.startsWith("(")) return -1;
  let depth = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === "(") depth++;
    else if (s[i] === ")" && --depth === 0) return i;
  }
  return -1;
}

/** The texts in the brackets of "((A),(B)…)", or null for anything else. */
function bracketed(s: string): string[] | null {
  if (closing(s) !== s.length - 1) return null;
  const out: string[] = [];
  let rest = s.slice(1, -1).trim();
  while (rest) {
    const end = closing(rest);
    if (end < 1) return null;
    out.push(rest.slice(1, end).trim());
    rest = rest.slice(end + 1).trim();
    if (!rest) break;
    if (!rest.startsWith(",") || !rest.slice(1).trim()) return null;
    rest = rest.slice(1).trim();
  }
  return out;
}

/** The logic rule a line is: OP,((C1),(C2)…),TARGET of conditions the rows show, two or more
 * for AND and OR, one for NOT; null for anything else (a logic rule in it among them). */
function logicOf(line: string): Omit<LogicLine, "key"> | null {
  const cut = line.lastIndexOf(",");
  const comma = line.indexOf(",");
  if (comma < 0 || cut <= comma) return null;
  const op = line.slice(0, comma).trim().toUpperCase();
  if (!(LOGIC_OPS as readonly string[]).includes(op)) return null;
  const parts = bracketed(line.slice(comma + 1, cut).trim());
  const conds = parts?.map(condOf) ?? [];
  if (!parts || conds.some((c) => !c) || (op === "NOT" ? conds.length !== 1 : conds.length < 2)) return null;
  return { kind: "logic", op: op as LogicOp, conds: conds as Cond[], target: line.slice(cut + 1).trim() };
}

/** The row of one line of the text that is not blank. */
export function rowOf(line: string): RuleRow {
  const text = line.trim();
  if (text.startsWith("#")) return { key: rowKey(), kind: "comment", text };
  const rule = ruleOf(text) ?? logicOf(text);
  return rule ? { key: rowKey(), ...rule } : { key: rowKey(), kind: "raw", text };
}

/** The rows of the text, and for each the line it is on (from 1): what a refusal names. */
export function rowsOf(text: string): { rows: RuleRow[]; lines: number[] } {
  const rows: RuleRow[] = [];
  const lines: number[] = [];
  text.split("\n").forEach((raw, i) => {
    if (!raw.trim()) return;
    rows.push(rowOf(raw));
    lines.push(i + 1);
  });
  return { rows, lines };
}

/** A condition as the server reads it, no-resolve only where its type takes it. */
const condText = (c: Cond) => `${c.type},${c.value.trim()}${c.noResolve && takesNoResolve(c.type) ? ",no-resolve" : ""}`;

/** The line of a row. A comment keeps its "#": a row that lost it is still a comment. */
export function lineOf(row: RuleRow): string {
  switch (row.kind) {
    case "rule":
      return `${row.type},${row.value.trim()},${row.target}${row.noResolve && takesNoResolve(row.type) ? ",no-resolve" : ""}`;
    case "logic": {
      if (row.op !== "NOT" && row.conds.length === 1) return lineOf({ key: row.key, kind: "rule", ...row.conds[0]!, target: row.target });
      const conds = row.op === "NOT" ? row.conds.slice(0, 1) : row.conds;
      return `${row.op},(${conds.map((c) => `(${condText(c)})`).join(",")}),${row.target}`;
    }
    case "comment":
      return row.text.trim().startsWith("#") ? row.text.trim() : `# ${row.text.trim()}`;
    case "raw":
      return row.text.trim();
  }
}

/** The text of the rows, a line each. */
export const textOf = (rows: RuleRow[]) => rows.map(lineOf).join("\n");

/** A new condition: a site, the commonest. */
const newCond = (): Cond => ({ type: "DOMAIN-SUFFIX", value: "", noResolve: false });

/** A new rule of the rows: a site sent past the tunnel, the commonest. */
export const newRule = (target: string): RuleLine => ({ key: rowKey(), kind: "rule", ...newCond(), target });

/** A new comment of the rows, ready for its words after the "#". */
export const newComment = (): RuleRow => ({ key: rowKey(), kind: "comment", text: "# " });

/** The row with one more condition: a plain rule becomes an AND of its condition and the new one. A NOT takes no more. */
export function withCond(row: RuleLine | LogicLine): LogicLine {
  if (row.kind === "rule") {
    const { key, type, value, noResolve, target } = row;
    return { key, kind: "logic", op: "AND", conds: [{ type, value, noResolve }, newCond()], target };
  }
  return row.op === "NOT" ? row : { ...row, conds: [...row.conds, newCond()] };
}

/** The row without its condition i; the last one stays. */
export const withoutCond = (row: LogicLine, i: number): LogicLine => (row.conds.length > 1 ? { ...row, conds: row.conds.filter((_, j) => j !== i) } : row);

/** Whether the row can take op: NOT is of one condition. */
export const takesOp = (row: LogicLine, op: LogicOp) => op !== "NOT" || row.conds.length === 1;

/** The row with op, when it can take it. */
export const withOp = (row: LogicLine, op: LogicOp): LogicLine => (takesOp(row, op) ? { ...row, op } : row);

/**
 * The targets that name servers (routing.ServerTarget): a node, a connection (inbound) or a
 * protocol. The selects list the panel's own, and show one a saved rule names that is gone
 * apart, so that it is not dropped without a word.
 */
type ServerTarget = { id: string; label: string };
export type ServerTargets = { nodes: ServerTarget[]; inbounds: ServerTarget[]; protos: ServerTarget[] };

type NodeOf = { id: number; name: string; local: boolean };
type InboundOf = { id: number; node_id: number; name: string; type: string };
type ProtoOf = { type: string; title: string };

/**
 * The panel's targets of servers: each node by its name (thisServer for the panel's own one
 * without a name), each connection as "node · connection (protocol)", each protocol the
 * connections have, by its title, in the order of protos (the panel's schema). A protocol the
 * schema does not name (not read yet, not readable) is the connections' all the same: it
 * follows by its type, never shown as gone. On a panel installed alone (localNode false) an
 * own node its database has all the same serves no one: it and its connections are no target.
 */
export function serverTargets(nodes: NodeOf[], inbounds: InboundOf[], protos: ProtoOf[], thisServer: string, localNode: boolean): ServerTargets {
  const idle = new Set(nodes.filter((n) => idleOwn(n, localNode)).map((n) => n.id));
  const serving = nodes.filter((n) => !idle.has(n.id));
  const conns = inbounds.filter((x) => !idle.has(x.node_id));
  const nodeName = (id: number) => {
    const n = serving.find((x) => x.id === id);
    return n?.name || (n?.local ? thisServer : `#${id}`);
  };
  const title = (type: string) => protos.find((p) => p.type === type)?.title ?? type;
  const used = new Set(conns.map((x) => x.type));
  const named = protos.map((p) => p.type).filter((type) => used.has(type));
  const types = [...named, ...[...used].filter((type) => !named.includes(type))];
  return {
    nodes: serving.map((n) => ({ id: `node:${n.id}`, label: nodeName(n.id) })),
    inbounds: conns.map((x) => ({ id: `inbound:${x.id}`, label: `${nodeName(x.node_id)} · ${x.name} (${title(x.type)})` })),
    protos: types.map((type) => ({ id: `proto:${type}`, label: title(type) })),
  };
}

/** The kind of a target that names servers, or null for any other target. */
export function serverKind(target: string): keyof ServerTargets | null {
  const prefix = target.slice(0, target.indexOf(":") + 1).toLowerCase();
  return prefix === "node:" ? "nodes" : prefix === "inbound:" ? "inbounds" : prefix === "proto:" ? "protos" : null;
}

/**
 * The targets with value among them: a target of servers the panel has not (a node or a
 * connection deleted since, a protocol no connection has now) joins its kind, labelled by
 * gone (with its id or type), so a select shows it as it is saved.
 */
export function withValue(targets: ServerTargets, value: string, gone: (kind: keyof ServerTargets, id: string) => string): ServerTargets {
  const kind = serverKind(value);
  if (!kind || targets[kind].some((x) => x.id === value)) return targets;
  return { ...targets, [kind]: [...targets[kind], { id: value, label: gone(kind, value.slice(value.indexOf(":") + 1)) }] };
}
