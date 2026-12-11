// The «Сертификат» tab of a node's settings without its screen: when it offers to get the node's
// public certificate now.
import type { Schemas } from "../../../api/client";

type Node = Schemas["NodeInfo"];

/** «Получить сейчас» is offered while the node has no public certificate yet or its order failed. */
export function canGetNow(node: Node): boolean {
  const tls = node.tls;
  const order = tls?.acme;
  // The panel orders only for a remote node without an own certificate; a node too old to
  // answer the CA's check is updated first, which its card offers.
  const canOrder = !!order && tls?.kind !== "custom" && !(order.error === "node_outdated" && node.behind);
  const needed = tls?.kind !== "acme" || !!order?.error;
  return canOrder && needed;
}
