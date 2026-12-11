import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { canGetNow } from "./cert-tab-model";

type Node = Schemas["NodeInfo"];
type TLS = NonNullable<Node["tls"]>;
type Order = Schemas["NodeStatus"];

/** A remote node, up to date, whose protocols on TLS have the certificate tls (none without it). */
const node = (tls?: Partial<TLS>, over: Partial<Node> = {}) =>
  ({ id: 7, local: false, behind: false, tls: tls && { kind: "self-signed", pinned: false, ...tls }, ...over }) as unknown as Node;

/** The panel's order of the node's public certificate. */
const order = (over: Partial<Order> = {}): Order => ({ identifier: "nl.example.com", ...over });

describe("«Получить сейчас» on a node's Certificate tab", () => {
  it("is offered where the panel orders and the node has no public certificate yet", () => {
    expect(canGetNow(node({ kind: "self-signed", acme: order() }))).toBe(true);
    expect(canGetNow(node({ kind: "self-signed", pinned: true, acme: order({ ordering: true }) }))).toBe(true);
    expect(canGetNow(node({ kind: "panel", acme: order() }))).toBe(true);
  });

  it("is offered again after an order failed, a public certificate there or not", () => {
    expect(canGetNow(node({ kind: "acme", acme: order({ error: "rate_limited" }) }))).toBe(true);
    expect(canGetNow(node({ kind: "self-signed", acme: order({ error: "port80_busy" }) }))).toBe(true);
  });

  it("is not offered once the public certificate is there", () => {
    expect(canGetNow(node({ kind: "acme", acme: order() }))).toBe(false);
    expect(canGetNow(node({ kind: "acme", acme: order({ error: "" }) }))).toBe(false);
  });

  it("is not offered where the panel does not order: no order, or an own certificate", () => {
    expect(canGetNow(node())).toBe(false);
    expect(canGetNow(node({ kind: "self-signed" }))).toBe(false);
    expect(canGetNow(node({ kind: "custom", acme: order() }))).toBe(false);
    expect(canGetNow(node({ kind: "custom", acme: order({ error: "acme_failed" }) }))).toBe(false);
  });

  it("leaves a node too old for the CA's check to its update", () => {
    expect(canGetNow(node({ kind: "self-signed", acme: order({ error: "node_outdated" }) }, { behind: true }))).toBe(false);
    expect(canGetNow(node({ kind: "acme", acme: order({ error: "node_outdated" }) }, { behind: true }))).toBe(false);
    // A node no longer behind is ordered for again, and a node behind still retries another refusal.
    expect(canGetNow(node({ kind: "self-signed", acme: order({ error: "node_outdated" }) }))).toBe(true);
    expect(canGetNow(node({ kind: "self-signed", acme: order({ error: "rate_limited" }) }, { behind: true }))).toBe(true);
  });
});
