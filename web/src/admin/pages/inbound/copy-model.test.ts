import { describe, expect, it } from "vitest";
import type { Inbound } from "../../../api/client";
import { looseErrors } from "../../../lib/fields";
import { copyErrorPaths, copyPlan } from "./copy-model";

/** A VLESS REALITY protocol on node 1 as the copy reads it. */
const original = (over: Partial<Inbound> = {}) => ({ id: 12, node_id: 1, dest: "www.microsoft.com:443", server_names: ["www.microsoft.com"], ...over }) as Inbound;

type CopyForm = Parameters<typeof copyPlan>[1];

/** The copy form as the drawer opens it on i, with `edit` made. */
const form = (i: Inbound, edit: Partial<CopyForm> = {}): CopyForm => ({ node: i.node_id, port: "", dest: i.dest ?? "", sni: i.server_names?.[0] ?? "", ...edit });

describe("the copy of a protocol", () => {
  const i = original();

  it("sends nothing of what the admin left as it was", () => {
    expect(copyPlan(i, form(i))).toEqual({ body: {} });
  });

  it("sends another node and a port typed, trimmed", () => {
    expect(copyPlan(i, form(i, { node: 5, port: " 8443 " }))).toEqual({ body: { node_id: 5, port: "8443" } });
    expect(copyPlan(i, form(i, { port: "  " }))).toEqual({ body: {} });
  });

  it("sends a REALITY site changed: by name alone, by IP with the name clients send", () => {
    expect(copyPlan(i, form(i, { dest: " www.apple.com:443 " }))).toEqual({ body: { dest: "www.apple.com:443" } });
    expect(copyPlan(i, form(i, { dest: " 1.2.3.4:443 ", sni: " www.apple.com " }))).toEqual({ body: { dest: "1.2.3.4:443", server_name: "www.apple.com" } });
  });

  it("refuses a site by IP without the name clients send", () => {
    expect(copyPlan(i, form(i, { dest: "1.2.3.4:443", sni: " " }))).toEqual({ errors: { server_name: expect.any(String) } });
    expect(copyPlan(i, form(i, { node: 5, port: "8443", dest: "1.2.3.4:443", sni: "" }))).toEqual({ errors: { server_name: expect.any(String) } });
  });

  it("sends the site again when only its name changed", () => {
    // A site picked near the node comes with a name of its own, a site by name too.
    expect(copyPlan(i, form(i, { sni: "www.apple.com" }))).toEqual({ body: { dest: "www.microsoft.com:443" } });
    const byIP = original({ dest: "1.2.3.4:443", server_names: ["www.apple.com"] });
    expect(copyPlan(byIP, form(byIP, { sni: "www.icloud.com" }))).toEqual({ body: { dest: "1.2.3.4:443", server_name: "www.icloud.com" } });
  });

  it("keeps the original's site for a field emptied, and a site by IP without a name as it was", () => {
    expect(copyPlan(i, form(i, { dest: " " }))).toEqual({ body: {} });
    const bare = original({ dest: "1.2.3.4:443", server_names: undefined });
    expect(copyPlan(bare, form(bare))).toEqual({ body: {} });
  });

  it("sends no site for a protocol without REALITY", () => {
    const tls = original({ dest: undefined, server_names: undefined });
    expect(copyPlan(tls, form(tls, { dest: "www.apple.com:443", sni: "www.apple.com" }))).toEqual({ body: {} });
  });
});

describe("the refusals of the copy form", () => {
  it("shows under its fields the port, the node while there is one to pick, and the REALITY site", () => {
    expect(copyErrorPaths({ others: false, reality: false, dest: "" })).toEqual(["port"]);
    expect(copyErrorPaths({ others: true, reality: false, dest: "" })).toEqual(["port", "node_id"]);
    expect(copyErrorPaths({ others: false, reality: true, dest: "www.apple.com:443" })).toEqual(["port", "dest"]);
    expect(copyErrorPaths({ others: true, reality: true, dest: "1.2.3.4:443" })).toEqual(["port", "node_id", "dest", "server_name"]);
  });

  it("leaves to the banner over the form what no field of it shows", () => {
    expect(copyErrorPaths({ others: false, reality: false, dest: "1.2.3.4:443" })).toEqual(["port"]);
    // The template the other node's core refused has no field in the copy.
    const errors = { config: "core_refused", port: "port_busy", node_id: "node_off" };
    expect(looseErrors(errors, copyErrorPaths({ others: false, reality: true, dest: "" }))).toEqual(["core_refused", "node_off"]);
  });
});
