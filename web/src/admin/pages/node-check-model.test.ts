import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { internetLine, joinDone, joinList, joinReady, type JoinStep } from "./node-check-model";

type Node = Schemas["NodeInfo"];
type Hello = NonNullable<Node["hello"]>;
type Check = Schemas["CheckView"];
type Item = Schemas["CheckItem"];

// The fields the steps read; the rest of a node does not matter to them. By default a node just
// added: the panel has not reached it yet, and it has not said hello.
const node = (over: Partial<Node> = {}) => ({ status: "unknown", address: "203.0.113.7:8443", listeners: 0, listeners_ok: 0, ...over }) as Node;
/** A node that answers, with all of its 3 protocols running. */
const up = (over: Partial<Node> = {}) => node({ status: "ok", listeners: 3, listeners_ok: 3, ...over });
/** A hello of the node that the panel could not answer, with `over` made. */
const hello = (over: Partial<Hello> = {}): Hello => ({ at: "2026-12-11T09:00:00Z", ip_differs: false, ok: false, ...over });
const check = (...items: Item[]): Check => ({ at: "2026-12-11T09:05:00Z", items, report: "" });
const internet = (status: Item["status"]): Item => ({ id: "node_internet", status });
/** The check's word that the node is too old to be asked about the internet. */
const tooOld: Item = { id: "diagnose", status: "warn", code: "old_node" };

/** The step `key` of node n's list. */
const step = (n: Node, key: JoinStep["key"], c?: Check) => joinList(n, c).steps.find((s) => s.key === key);

describe("joinReady", () => {
  it("is a node that answers with every protocol running", () => {
    expect(joinReady(up())).toBe(true);
  });
  it("is not a node with a protocol down, without protocols, that does not answer, or none", () => {
    expect(joinReady(up({ listeners_ok: 2 }))).toBe(false);
    expect(joinReady(up({ listeners: 0, listeners_ok: 0 }))).toBe(false);
    expect(joinReady(node({ status: "error", listeners: 3, listeners_ok: 3 }))).toBe(false);
    expect(joinReady(node({ listeners: 3, listeners_ok: 3 }))).toBe(false);
    expect(joinReady(undefined)).toBe(false);
  });
});

describe("internetLine", () => {
  it("is the check's line of the internet from the node", () => {
    const line = internet("fail");
    expect(internetLine(check(tooOld, line))).toBe(line);
  });
  it("is none before the check, or in a check without it", () => {
    expect(internetLine(undefined)).toBeUndefined();
    expect(internetLine(check(tooOld, { id: "internet", status: "ok" }))).toBeUndefined();
  });
});

describe("joinDone", () => {
  it("is done once the internet from a ready node passed", () => {
    expect(joinDone(up(), check(internet("ok")))).toBe(true);
  });
  it("is done with a ready node too old to be asked about the internet, whatever its line says", () => {
    expect(joinDone(up(), check(tooOld))).toBe(true);
    expect(joinDone(up(), check(tooOld, internet("fail")))).toBe(true);
  });
  it("waits while the internet fails, warns or is not checked yet", () => {
    expect(joinDone(up(), check(internet("fail")))).toBe(false);
    expect(joinDone(up(), check(internet("warn")))).toBe(false);
    expect(joinDone(up(), check())).toBe(false);
    expect(joinDone(up(), undefined)).toBe(false);
  });
  it("takes only the check's own word that the node is too old", () => {
    expect(joinDone(up(), check({ id: "diagnose", status: "warn", code: "busy" }))).toBe(false);
    expect(joinDone(up(), check({ id: "node_internet", status: "skip", code: "old_node" }))).toBe(false);
  });
  it("waits for the node's protocols first", () => {
    expect(joinDone(up({ listeners_ok: 2 }), check(internet("ok")))).toBe(false);
    expect(joinDone(undefined, check(internet("ok")))).toBe(false);
  });
});

describe("joinList", () => {
  it("waits at every step of a node just added, not installed yet", () => {
    expect(joinList(node(), undefined)).toEqual({
      installed: false,
      steps: [
        { key: "install", status: "wait", text: t("nodeCheck.join.install") },
        { key: "reach", status: "wait", text: t("nodeCheck.join.reachWait", { port: "8443" }) },
        { key: "key", status: "wait", text: t("nodeCheck.join.keyWait") },
        { key: "protocols", status: "wait", text: t("nodeCheck.join.protocolsWait") },
        { key: "internet", status: "wait", text: t("nodeCheck.join.internetWait") },
      ],
    });
  });
  it("names the port of the node's address", () => {
    expect(step(node(), "reach")?.text).toBe("Панель стучится на порт 8443");
    expect(step(node({ address: "[2001:db8::7]:9443" }), "reach")?.text).toBe(t("nodeCheck.join.reachWait", { port: "9443" }));
    expect(step(up(), "reach")?.text).toBe("Панель достучалась до порта 8443");
  });

  it("knows the node is installed once it said hello, before the panel reaches it", () => {
    const n = node({ hello: hello({ ok: true }) });
    expect(joinList(n, undefined).installed).toBe(true);
    expect(step(n, "install")).toEqual({ key: "install", status: "done", text: t("nodeCheck.join.installDone") });
    // The panel answered the hello: nothing blocks the port, its next look gets there.
    expect(step(n, "reach")).toEqual({ key: "reach", status: "wait", text: t("nodeCheck.join.reachWait", { port: "8443" }) });
  });
  it("fails the reach when the panel could not answer the node's hello, by the hello's reason", () => {
    const params = { port: "8443" };
    expect(step(node({ error_code: "timeout", hello: hello({ code: "refused", params }) }), "reach")).toEqual({
      key: "reach",
      status: "fail",
      text: t("nodeCheck.join.reachWait", { port: "8443" }),
      problem: { reason: { code: "refused", params }, fix: "start_node" },
    });
    expect(step(node({ hello: hello({ code: "unreachable" }) }), "reach")?.problem?.fix).toBe("check_host");
    expect(step(node({ hello: hello({ code: "timeout" }) }), "reach")?.problem?.fix).toBe("open_port");
    expect(step(node({ hello: hello({ code: "dns" }) }), "reach")?.problem?.fix).toBe("open_port");
  });
  it("takes the link's reason and facts for a hello that names none", () => {
    const linkParams = { host: "203.0.113.7", port: "8443" };
    expect(step(node({ error_code: "unreachable", error_params: linkParams, hello: hello() }), "reach")?.problem).toEqual({ reason: { code: "unreachable", params: linkParams }, fix: "check_host" });
    expect(step(node({ error_code: "refused", hello: hello() }), "reach")?.problem).toEqual({ reason: { code: "refused" }, fix: "start_node" });
    // Neither says why: the words of an unknown reason, and the port to open.
    expect(step(node({ hello: hello() }), "reach")?.problem).toEqual({ reason: { code: "" }, fix: "open_port" });
    // An empty reason of the hello is its reason all the same.
    expect(step(node({ error_code: "refused", hello: hello({ code: "" }) }), "reach")?.problem).toEqual({ reason: { code: "" }, fix: "open_port" });
  });
  it("keeps the hello's facts over the link's", () => {
    const own = { port: "9443" };
    expect(step(node({ error_code: "timeout", error_params: { port: "8443" }, hello: hello({ code: "timeout", params: own }) }), "reach")?.problem?.reason?.params).toBe(own);
  });
  it("does not fail the reach while nothing blocks it for sure", () => {
    // Something answered on the port: whatever the hello said, the port is open.
    expect(step(node({ error_code: "pin_mismatch", hello: hello({ code: "timeout" }) }), "reach")).toEqual({ key: "reach", status: "done", text: t("nodeCheck.join.reach", { port: "8443" }) });
    expect(step(up({ hello: hello({ code: "timeout" }) }), "reach")?.status).toBe("done");
    // No hello yet: the node may still be installing.
    expect(step(node({ error_code: "timeout" }), "reach")).toEqual({ key: "reach", status: "wait", text: t("nodeCheck.join.reachWait", { port: "8443" }) });
  });

  it("counts something that answered on the port as installed and reached, and fails at the key", () => {
    const params = { port: "8443" };
    const n = node({ status: "error", error_code: "pin_mismatch", error_params: params });
    expect(joinList(n, undefined).installed).toBe(true);
    expect(step(n, "install")?.status).toBe("done");
    expect(step(n, "reach")?.status).toBe("done");
    expect(step(n, "key")).toEqual({ key: "key", status: "fail", text: t("nodeCheck.join.keyWait"), problem: { reason: { code: "pin_mismatch", params }, fix: "rekey" } });
  });
  it("fixes the key by what answered: a stale key, another program on the port, an error of the node", () => {
    expect(step(node({ error_code: "pin_mismatch" }), "key")?.problem?.fix).toBe("rekey");
    expect(step(node({ error_code: "tls" }), "key")?.problem?.fix).toBe("free_port");
    expect(step(node({ error_code: "http_status", error_params: { status: "502" } }), "key")?.problem).toEqual({ reason: { code: "http_status", params: { status: "502" } }, fix: "start_node" });
  });
  it("waits at the key, not installed yet, while nothing answers on the port", () => {
    for (const error_code of ["timeout", "refused", "unreachable", "dns", "unknown"] as const) {
      expect(step(node({ error_code }), "key")).toEqual({ key: "key", status: "wait", text: t("nodeCheck.join.keyWait") });
      expect(joinList(node({ error_code }), undefined).installed).toBe(false);
    }
  });
  it("has the key of a node that answers, and keeps the reason under it while the link still names one", () => {
    expect(step(up(), "key")).toEqual({ key: "key", status: "done", text: t("nodeCheck.join.key") });
    expect(step(up({ error_code: "tls" }), "key")).toEqual({ key: "key", status: "done", text: t("nodeCheck.join.key"), problem: { reason: { code: "tls" }, fix: "free_port" } });
  });
  it("has every step up to the key behind a node that answers", () => {
    const { steps, installed } = joinList(up(), undefined);
    expect(installed).toBe(true);
    expect(steps.map((s) => s.status)).toEqual(["done", "done", "done", "done", "wait"]);
  });

  it("counts the protocols of a node that answers, failing while some of them do not run", () => {
    expect(step(up({ listeners_ok: 1 }), "protocols")).toEqual({ key: "protocols", status: "fail", text: t("nodeCheck.join.protocols", { ok: 1, total: 3 }) });
    expect(step(up({ listeners_ok: 1 }), "protocols")?.text).toBe("Протоколы запущены 1/3");
    expect(step(up(), "protocols")).toEqual({ key: "protocols", status: "done", text: t("nodeCheck.join.protocols", { ok: 3, total: 3 }) });
  });
  it("waits for the protocols of a node that has none yet or does not answer", () => {
    expect(step(up({ listeners: 0, listeners_ok: 0 }), "protocols")).toEqual({ key: "protocols", status: "wait", text: t("nodeCheck.join.protocolsWait") });
    expect(step(node({ listeners: 3, listeners_ok: 1 }), "protocols")).toEqual({ key: "protocols", status: "wait", text: t("nodeCheck.join.protocolsWait") });
  });

  it("follows the internet line of the node's check, with the fix of a failed one", () => {
    expect(step(up(), "internet", check(internet("ok")))).toEqual({ key: "internet", status: "done", text: t("nodeCheck.join.internet") });
    expect(step(up(), "internet", check(internet("fail")))).toEqual({ key: "internet", status: "fail", text: t("nodeCheck.join.internetFail"), problem: { fix: "check_outbound" } });
    expect(step(up(), "internet", check(internet("warn")))).toEqual({ key: "internet", status: "wait", text: t("nodeCheck.join.internetWait") });
    expect(step(up(), "internet", check(internet("skip")))).toEqual({ key: "internet", status: "wait", text: t("nodeCheck.join.internetWait") });
    expect(step(up(), "internet", check())).toEqual({ key: "internet", status: "wait", text: t("nodeCheck.join.internetWait") });
  });
  it("asks to update a node too old to be asked about the internet, unless its line is in", () => {
    expect(step(up(), "internet", check(tooOld))).toEqual({ key: "internet", status: "wait", text: t("nodeCheck.join.internetSkip") });
    expect(step(up(), "internet", check(tooOld, internet("fail")))?.status).toBe("fail");
    expect(step(up(), "internet", check(tooOld, internet("ok")))?.status).toBe("done");
  });
});
