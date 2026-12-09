// The panel's own node, on the panel's server, as the pages take it. A panel installed alone
// (MIKAN_LOCAL_NODE=off, local_node false in me) has none that runs: its database may still
// hold one a backup brought along, which nothing runs and no subscription serves.

type Local = { local: boolean };
type Health = Local & { enabled: boolean; status: string };

/** The installer's command that adds a node on the panel's server to a panel installed alone. */
export const ADD_LOCAL_NODE_COMMAND = "mikan local-node add";

/** The panel's own node when it runs; none on a panel installed alone. */
export function ownNode<T extends Local>(nodes: readonly T[] | undefined, localNode: boolean): T | undefined {
  return localNode ? nodes?.find((n) => n.local) : undefined;
}

/** An own node that nothing runs: one a backup brought to a panel installed alone. */
export const idleOwn = (n: Local, localNode: boolean) => n.local && !localNode;

/** The nodes that run, an idle own node left out. */
export function runningNodes<T extends Local>(nodes: readonly T[], localNode: boolean): T[] {
  return nodes.filter((n) => !idleOwn(n, localNode));
}

/** How the panel's nodes answer, the ones turned off and an idle own node left out: what a panel installed alone shows in place of its own node. */
export function nodesHealth(nodes: readonly Health[], localNode: boolean): { total: number; down: number } {
  const on = runningNodes(nodes, localNode).filter((n) => n.enabled);
  return { total: on.length, down: on.filter((n) => n.status === "error").length };
}
