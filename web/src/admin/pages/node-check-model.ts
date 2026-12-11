// The steps of a node being added without their screen: how far it got by what the panel's link
// to it and its first check say, and of a failed step the reason and the fix. Pure, so the tests
// run in node.
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { portOf } from "../../lib/format";

type Node = Schemas["NodeInfo"];
type Check = Schemas["CheckView"];
type Item = Schemas["CheckItem"];

/** The link failures after the port opened: something answered on it, the node or not. */
const ANSWER_CODES = ["pin_mismatch", "tls", "http_status"];

/**
 * Why a step failed, and its fix. The reason is the node's code with the facts its words name;
 * the internet from the node has none, its step's own words say what failed.
 */
export type JoinProblem = { reason?: { code: string; params?: Record<string, string> }; fix: NonNullable<Item["fix"]> };

/** A step of a node being added: done, failed or waited for, in words. */
export type JoinStep = { key: "install" | "reach" | "key" | "protocols" | "internet"; status: "done" | "wait" | "fail"; text: string; problem?: JoinProblem };

/** The key drawer's list of a node being added: its steps, and whether the node is installed yet. */
export type JoinList = { steps: JoinStep[]; installed: boolean };

/** The node runs all its protocols: the steps before them (installed, reached, key) are behind it. */
export function joinReady(n: Node | undefined): boolean {
  return !!n && n.status === "ok" && n.listeners > 0 && n.listeners_ok === n.listeners;
}

/** The check's line of the internet from the node. */
export function internetLine(check: Check | undefined): Item | undefined {
  return check?.items.find((i) => i.id === "node_internet");
}

/** The node is too old for the check to ask it about the internet. */
function tooOldToAsk(check: Check | undefined): boolean {
  return !!check?.items.some((i) => i.id === "diagnose" && i.code === "old_node");
}

/**
 * Every step is done. A node that is ready has the earlier steps behind it (installed, reached,
 * key); the last is the internet from the node, or a node too old to be asked.
 */
export function joinDone(n: Node | undefined, check: Check | undefined): boolean {
  return joinReady(n) && (internetLine(check)?.status === "ok" || tooOldToAsk(check));
}

/** What the panel's link to the node says of the steps up to the key. */
type Link = { code: string; ok: boolean; installed: boolean; reached: boolean; blocked: boolean; answered: boolean };

function linkOf(n: Node): Link {
  const code = n.error_code ?? "";
  const hello = n.hello;
  const ok = n.status === "ok";
  const answered = ANSWER_CODES.includes(code);
  const reached = ok || answered;
  return {
    code,
    ok,
    installed: ok || !!hello || answered,
    reached,
    // Installed for sure (it said hello), and the panel still cannot get to its port.
    blocked: !reached && !!hello && !hello.ok,
    answered,
  };
}

function installStep({ installed }: Link): JoinStep {
  return { key: "install", status: installed ? "done" : "wait", text: installed ? t("nodeCheck.join.installDone") : t("nodeCheck.join.install") };
}

function reachStep(n: Node, { code, reached, blocked }: Link): JoinStep {
  const port = portOf(n.address);
  return {
    key: "reach",
    status: reached ? "done" : blocked ? "fail" : "wait",
    text: reached ? t("nodeCheck.join.reach", { port }) : t("nodeCheck.join.reachWait", { port }),
    problem: blocked ? reachProblem(n, code) : undefined,
  };
}

/** Why the panel cannot get to the port: its answer to the node's hello says, else the link. */
function reachProblem(n: Node, code: string): JoinProblem {
  const why = n.hello?.code ?? code;
  return {
    reason: { code: why, params: n.hello?.params ?? n.error_params },
    fix: why === "refused" ? "start_node" : why === "unreachable" ? "check_host" : "open_port",
  };
}

/** Something answered on the port and the link fails all the same: the key is where it stops. */
function keyStep(n: Node, { code, ok, answered }: Link): JoinStep {
  return {
    key: "key",
    status: ok ? "done" : answered ? "fail" : "wait",
    text: ok ? t("nodeCheck.join.key") : t("nodeCheck.join.keyWait"),
    problem: answered ? { reason: { code, params: n.error_params }, fix: code === "pin_mismatch" ? "rekey" : code === "tls" ? "free_port" : "start_node" } : undefined,
  };
}

function protocolsStep(n: Node, { ok }: Link): JoinStep {
  return {
    key: "protocols",
    status: joinReady(n) ? "done" : ok && n.listeners > 0 ? "fail" : "wait",
    text: ok && n.listeners > 0 ? t("nodeCheck.join.protocols", { ok: n.listeners_ok, total: n.listeners }) : t("nodeCheck.join.protocolsWait"),
  };
}

function internetStep(check: Check | undefined): JoinStep {
  const status = internetLine(check)?.status;
  if (status === "ok") return { key: "internet", status: "done", text: t("nodeCheck.join.internet") };
  if (status === "fail") return { key: "internet", status: "fail", text: t("nodeCheck.join.internetFail"), problem: { fix: "check_outbound" } };
  return { key: "internet", status: "wait", text: tooOldToAsk(check) ? t("nodeCheck.join.internetSkip") : t("nodeCheck.join.internetWait") };
}

/** The list of node n being added, by its link and its first check (none before it is ready). */
export function joinList(n: Node, check: Check | undefined): JoinList {
  const link = linkOf(n);
  return { steps: [installStep(link), reachStep(n, link), keyStep(n, link), protocolsStep(n, link), internetStep(check)], installed: link.installed };
}
