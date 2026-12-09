import { describe, expect, it } from "vitest";
import {
  lineOf,
  newRule,
  rowOf,
  rowsOf,
  serverKind,
  serverTargets,
  takesNoResolve,
  takesOp,
  textOf,
  withCond,
  withOp,
  withoutCond,
  withValue,
  type LogicLine,
  type RuleLine,
  type RuleRow,
} from "./rule-model";

const strip = (rows: RuleRow[]) => rows.map(({ key: _, ...r }) => r);

describe("rowsOf", () => {
  it("makes a row of each line, the comments rows of their own, and drops the blank lines", () => {
    const { rows, lines } = rowsOf("DOMAIN-SUFFIX, example.com ,DIRECT\n\n# banks\n  ip-cidr,10.0.0.0/8,PROXY,No-Resolve  \n");
    expect(strip(rows)).toEqual([
      { kind: "rule", type: "DOMAIN-SUFFIX", value: "example.com", target: "DIRECT", noResolve: false },
      { kind: "comment", text: "# banks" },
      { kind: "rule", type: "IP-CIDR", value: "10.0.0.0/8", target: "PROXY", noResolve: true },
    ]);
    expect(lines).toEqual([1, 3, 4]);
  });
  it("keeps a line that is no rule it can show as it is written", () => {
    for (const line of ["DOMAIN,a.example", "MATCH,a,b,c,d", "WHAT,a.example,DIRECT", "DOMAIN,a.example,DIRECT,no-resolve", "GEOIP,ru,DIRECT,maybe"]) {
      expect(strip([rowOf(line)])).toEqual([{ kind: "raw", text: line }]);
    }
  });
  it("gives every row a key of its own", () => {
    const { rows } = rowsOf("DOMAIN,a,DIRECT\nDOMAIN,a,DIRECT");
    expect(new Set(rows.map((r) => r.key)).size).toBe(2);
  });
  it("reads a logic rule of one level, no-resolve in its brackets", () => {
    expect(strip([rowOf("or, ( (domain-suffix,a.com) , (IP-CIDR,10.0.0.0/8,no-resolve) ), node:3")])).toEqual([
      {
        kind: "logic",
        op: "OR",
        conds: [
          { type: "DOMAIN-SUFFIX", value: "a.com", noResolve: false },
          { type: "IP-CIDR", value: "10.0.0.0/8", noResolve: true },
        ],
        target: "node:3",
      },
    ]);
    expect(strip([rowOf("NOT,((PROCESS-NAME,Telegram.exe)),proto:hysteria2")])).toEqual([
      { kind: "logic", op: "NOT", conds: [{ type: "PROCESS-NAME", value: "Telegram.exe", noResolve: false }], target: "proto:hysteria2" },
    ]);
    expect(strip([rowOf(String.raw`AND,((DOMAIN-REGEX,^(a|b)\.com$),(NETWORK,TCP)),inbound:7`)])[0]).toMatchObject({ kind: "logic", conds: [{ value: String.raw`^(a|b)\.com$` }, { value: "TCP" }] });
  });
  it("keeps what the rows cannot show of logic rules as it is written: a logic rule in one, a NOT of two, an AND of one", () => {
    for (const line of [
      "AND,((DOMAIN,a.com),(NOT,((NETWORK,UDP)))),DIRECT",
      "OR,((AND,((NETWORK,TCP),(DST-PORT,443))),(DOMAIN,b.com)),node:2",
      "NOT,((DOMAIN,a.com),(DOMAIN,b.com)),DIRECT",
      "AND,((DOMAIN,a.com)),DIRECT",
      "AND,((DOMAIN,a.com),(WHAT,b)),DIRECT",
      "AND,((DOMAIN,a.com)(DOMAIN,b.com)),DIRECT",
      "AND,((DOMAIN,a.com),),DIRECT",
      "AND,((DOMAIN,a.com),(DOMAIN,b.com))",
    ]) {
      expect(strip([rowOf(line)])).toEqual([{ kind: "raw", text: line }]);
    }
  });
});

describe("textOf", () => {
  it("gives the text back line for line, comments where they were", () => {
    const text = [
      "DOMAIN-SUFFIX,example.com,DIRECT",
      "# banks",
      "IP-CIDR,10.0.0.0/8,PROXY,no-resolve",
      "AND,((NETWORK,UDP),(DST-PORT,443)),REJECT",
      "OR,((PROCESS-NAME,Telegram.exe),(GEOIP,telegram,no-resolve)),proto:hysteria2",
      "NOT,((DOMAIN-SUFFIX,ru)),node:2",
      "PROCESS-NAME,Discord.exe,inbound:7",
      "AND,((DOMAIN,a.com),(NOT,((NETWORK,UDP)))),DIRECT",
    ].join("\n");
    expect(textOf(rowsOf(text).rows)).toBe(text);
  });
  it("writes the rules as the server reads them", () => {
    expect(lineOf({ key: "k", kind: "rule", type: "DOMAIN", value: " a.example ", target: "PROXY", noResolve: true })).toBe("DOMAIN,a.example,PROXY");
    expect(lineOf({ key: "k", kind: "rule", type: "GEOIP", value: "ru", target: "DIRECT", noResolve: true })).toBe("GEOIP,ru,DIRECT,no-resolve");
    expect(lineOf({ key: "k", kind: "comment", text: "banks" })).toBe("# banks");
    const logic: LogicLine = {
      key: "k",
      kind: "logic",
      op: "AND",
      conds: [
        { type: "DOMAIN", value: " a.example ", noResolve: true },
        { type: "IP-CIDR", value: "10.0.0.0/8", noResolve: true },
      ],
      target: "node:5",
    };
    expect(lineOf(logic)).toBe("AND,((DOMAIN,a.example),(IP-CIDR,10.0.0.0/8,no-resolve)),node:5");
  });
  it("puts the rows in the order they are dragged to", () => {
    const { rows } = rowsOf("DOMAIN,a,DIRECT\n# b\nOR,((DOMAIN,c),(DOMAIN,d)),PROXY\nAND,((DOMAIN,e),(NOT,((NETWORK,UDP)))),DIRECT");
    expect(textOf([rows[2]!, rows[3]!, rows[0]!, rows[1]!])).toBe("OR,((DOMAIN,c),(DOMAIN,d)),PROXY\nAND,((DOMAIN,e),(NOT,((NETWORK,UDP)))),DIRECT\nDOMAIN,a,DIRECT\n# b");
  });
});

describe("conditions", () => {
  const rule = (line: string) => rowOf(line) as RuleLine;
  it("+ condition makes a plain rule an AND of its condition and a new one, the same row", () => {
    const row = rule("IP-CIDR,10.0.0.0/8,proto:vless,no-resolve");
    const and = withCond(row);
    expect(and).toMatchObject({ key: row.key, kind: "logic", op: "AND", target: "proto:vless" });
    expect(lineOf({ ...and, conds: [and.conds[0]!, { type: "NETWORK", value: "UDP", noResolve: false }] })).toBe("AND,((IP-CIDR,10.0.0.0/8,no-resolve),(NETWORK,UDP)),proto:vless");
    expect(withCond(and).conds).toHaveLength(3);
  });
  it("NOT is of one condition: an AND of two cannot become one, a NOT takes no more", () => {
    const and = withCond(rule("DOMAIN,a.com,DIRECT"));
    expect(takesOp(and, "NOT")).toBe(false);
    expect(withOp(and, "NOT").op).toBe("AND");
    expect(withOp(and, "OR").op).toBe("OR");
    const one = withoutCond(and, 1);
    expect(one.conds).toHaveLength(1);
    expect(lineOf(one)).toBe("DOMAIN,a.com,DIRECT");
    const not = withOp(one, "NOT");
    expect(lineOf(not)).toBe("NOT,((DOMAIN,a.com)),DIRECT");
    expect(withCond(not)).toBe(not);
    expect(withoutCond(not, 0)).toBe(not);
  });
  it("a new rule is a site of no value yet to the target given", () => {
    expect(newRule("DIRECT")).toMatchObject({ kind: "rule", type: "DOMAIN-SUFFIX", value: "", target: "DIRECT", noResolve: false });
  });
  it("only an IP type takes no-resolve", () => {
    expect(takesNoResolve("IP-CIDR")).toBe(true);
    expect(takesNoResolve("DOMAIN")).toBe(false);
  });
});

describe("targets of servers", () => {
  const targets = serverTargets(
    [
      { id: 1, name: "🇳🇱 Нидерланды", local: false },
      { id: 2, name: "", local: true },
    ],
    [
      { id: 7, node_id: 1, name: "Reality", type: "vless" },
      { id: 8, node_id: 2, name: "Hy2", type: "hysteria2" },
    ],
    [
      { type: "vless", title: "VLESS" },
      { type: "trojan", title: "Trojan" },
      { type: "hysteria2", title: "Hysteria2" },
    ],
    "сервер панели",
    true,
  );
  it("names the nodes, the connections by their node and protocol, and the protocols the connections have", () => {
    expect(targets).toEqual({
      nodes: [
        { id: "node:1", label: "🇳🇱 Нидерланды" },
        { id: "node:2", label: "сервер панели" },
      ],
      inbounds: [
        { id: "inbound:7", label: "🇳🇱 Нидерланды · Reality (VLESS)" },
        { id: "inbound:8", label: "сервер панели · Hy2 (Hysteria2)" },
      ],
      protos: [
        { id: "proto:vless", label: "VLESS" },
        { id: "proto:hysteria2", label: "Hysteria2" },
      ],
    });
  });
  it("shows a saved target that is gone apart instead of dropping it", () => {
    const gone = (kind: string, id: string) => `${kind} #${id}`;
    expect(withValue(targets, "node:9", gone).nodes.at(-1)).toEqual({ id: "node:9", label: "nodes #9" });
    expect(withValue(targets, "inbound:3", gone).inbounds.at(-1)).toEqual({ id: "inbound:3", label: "inbounds #3" });
    expect(withValue(targets, "proto:tuic", gone).protos.at(-1)).toEqual({ id: "proto:tuic", label: "protos #tuic" });
    expect(withValue(targets, "node:1", gone)).toBe(targets);
    expect(withValue(targets, "DIRECT", gone)).toBe(targets);
    expect([serverKind("node:1"), serverKind("Inbound:2"), serverKind("proto:vless"), serverKind("PROXY")]).toEqual(["nodes", "inbounds", "protos", null]);
  });
  it("has the protocols of the connections by their type while the panel's schema is not read", () => {
    const inbounds = [
      { id: 7, node_id: 1, name: "Reality", type: "vless" },
      { id: 8, node_id: 1, name: "Hy2", type: "hysteria2" },
      { id: 9, node_id: 1, name: "Reality 2", type: "vless" },
    ];
    expect(serverTargets([{ id: 1, name: "NL", local: false }], inbounds, [], "", true).protos).toEqual([
      { id: "proto:vless", label: "vless" },
      { id: "proto:hysteria2", label: "hysteria2" },
    ]);
    // A type the schema does not name is the connection's all the same.
    expect(serverTargets([], inbounds, [{ type: "hysteria2", title: "Hysteria2" }], "", true).protos).toEqual([
      { id: "proto:hysteria2", label: "Hysteria2" },
      { id: "proto:vless", label: "vless" },
    ]);
  });
  it("leaves out an own node a panel installed alone does not run, with its connections and their protocols", () => {
    const nodes = [
      { id: 1, name: "", local: true },
      { id: 2, name: "NL", local: false },
    ];
    const inbounds = [
      { id: 7, node_id: 1, name: "Hy2", type: "hysteria2" },
      { id: 8, node_id: 2, name: "Reality", type: "vless" },
    ];
    expect(serverTargets(nodes, inbounds, [], "сервер панели", false)).toEqual({
      nodes: [{ id: "node:2", label: "NL" }],
      inbounds: [{ id: "inbound:8", label: "NL · Reality (vless)" }],
      protos: [{ id: "proto:vless", label: "vless" }],
    });
    // A saved rule that names it shows it apart, as one that is gone.
    const gone = (kind: string, id: string) => `${kind} #${id}`;
    expect(withValue(serverTargets(nodes, inbounds, [], "", false), "node:1", gone).nodes.at(-1)).toEqual({ id: "node:1", label: "nodes #1" });
  });
});
