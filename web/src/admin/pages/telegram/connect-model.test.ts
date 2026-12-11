import { describe, expect, it } from "vitest";
import { ApiError, errorText, type Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { fieldOrErrorText, pickedNode, routeBody, routeChanged, routeHow, routeNowText, routeReady, tunnels, type RouteEdit } from "./connect-model";

type Route = Schemas["TelegramRoute"];

// The fields the helpers read; the rest of a node does not matter to them.
const node = (id: number, name: string, version?: string) => ({ id, name, version }) as Schemas["NodeInfo"];

/** The panel's other nodes: one new enough, one too old to carry the bot, one not heard from yet. */
const remote = [node(1, "Frankfurt", "0.5.3"), node(2, "Helsinki", "0.4.1"), node(3, "Amsterdam")];

const edit = (e: Partial<RouteEdit> = {}): RouteEdit => ({ mode: "direct", picked: 0, proxy: "", ...e });

describe("tunnels", () => {
  it("is true for a node of 0.4.2 or later", () => {
    expect(tunnels("0.4.2")).toBe(true);
    expect(tunnels("0.4.10")).toBe(true);
    expect(tunnels("0.5.0")).toBe(true);
    expect(tunnels("0.10.0")).toBe(true);
    expect(tunnels("1.0.0")).toBe(true);
  });
  it("is false for a node before 0.4.2", () => {
    expect(tunnels("0.4.1")).toBe(false);
    expect(tunnels("0.3.9")).toBe(false);
    expect(tunnels("0.0.0")).toBe(false);
  });
  it("reads the first three numbers and nothing after them", () => {
    expect(tunnels("0.4.2-rc.1")).toBe(true);
    expect(tunnels("0.4.1-rc.9")).toBe(false);
    expect(tunnels("0.4.1.5")).toBe(false);
  });
  it("gives a dev build and a node not heard from yet the benefit of the doubt", () => {
    expect(tunnels(undefined)).toBe(true);
    expect(tunnels("")).toBe(true);
    expect(tunnels("dev")).toBe(true);
    expect(tunnels("0.4")).toBe(true);
    expect(tunnels("v0.4.1")).toBe(true);
  });
});

describe("pickedNode", () => {
  it("keeps a node of the list that can carry the bot, one of an unknown version too", () => {
    expect(pickedNode(remote, 1)).toBe(1);
    expect(pickedNode(remote, 3)).toBe(3);
  });
  it("drops a node the list no longer has and one too old", () => {
    expect(pickedNode(remote, 9)).toBe(0);
    expect(pickedNode(remote, 2)).toBe(0);
    expect(pickedNode([], 1)).toBe(0);
  });
  it("keeps none as none", () => {
    expect(pickedNode(remote, 0)).toBe(0);
  });
});

describe("routeNowText", () => {
  it("says the route as saved", () => {
    expect(routeNowText({ mode: "direct" }, remote)).toBe(t("telegram.routeNowDirect"));
    expect(routeNowText({ mode: "node", node_id: 2 }, remote)).toBe(t("telegram.routeNowNode", { name: "Helsinki" }));
    expect(routeNowText({ mode: "proxy", proxy: "socks5://203.0.113.5:1080" }, remote)).toBe(t("telegram.routeNowProxy", { proxy: "socks5://203.0.113.5:1080" }));
  });
  it("names a node the list no longer has by its number", () => {
    expect(routeNowText({ mode: "node", node_id: 9 }, remote)).toBe(t("telegram.routeNowNode", { name: "#9" }));
  });
  it("leaves the address out while the proxy has none", () => {
    expect(routeNowText({ mode: "proxy" }, remote)).toBe(t("telegram.routeNowProxy", { proxy: "" }));
  });
});

describe("routeHow", () => {
  it("names the node, the proxy's address or the direct way a save took", () => {
    expect(routeHow({ mode: "node", node_id: 1 }, remote)).toBe("Frankfurt");
    expect(routeHow({ mode: "proxy", proxy: "http://198.51.100.7:3128" }, remote)).toBe("http://198.51.100.7:3128");
    expect(routeHow({ mode: "direct", node_id: 1, proxy: "http://198.51.100.7:3128" }, remote)).toBe(t("telegram.routeDirectShort"));
  });
  it("names a node the list no longer has by its number, and keeps a node's empty name", () => {
    expect(routeHow({ mode: "node", node_id: 9 }, remote)).toBe("#9");
    expect(routeHow({ mode: "node", node_id: 4 }, [node(4, "")])).toBe("");
  });
  it("says nothing of a proxy without an address", () => {
    expect(routeHow({ mode: "proxy" }, remote)).toBe("");
  });
});

describe("routeChanged", () => {
  const direct: Route = { mode: "direct" };
  const viaNode: Route = { mode: "node", node_id: 1 };
  const viaProxy: Route = { mode: "proxy", proxy: "socks5://203.0.113.5:1080" };

  it("is false while the edit is the saved route", () => {
    expect(routeChanged(edit(), direct)).toBe(false);
    expect(routeChanged(edit({ mode: "node", picked: 1 }), viaNode)).toBe(false);
    expect(routeChanged(edit({ mode: "proxy" }), viaProxy)).toBe(false);
  });
  it("is true for another mode", () => {
    expect(routeChanged(edit({ mode: "node", picked: 1 }), direct)).toBe(true);
    expect(routeChanged(edit(), viaProxy)).toBe(true);
  });
  it("is true for another node, and a saved route without one counts as none", () => {
    expect(routeChanged(edit({ mode: "node", picked: 3 }), viaNode)).toBe(true);
    expect(routeChanged(edit({ mode: "node", picked: 0 }), viaNode)).toBe(true);
    expect(routeChanged(edit({ mode: "node", picked: 0 }), { mode: "node" })).toBe(false);
  });
  it("is true for a proxy typed, not for blanks", () => {
    expect(routeChanged(edit({ mode: "proxy", proxy: "socks5://203.0.113.5:1080" }), viaProxy)).toBe(true);
    expect(routeChanged(edit({ mode: "proxy", proxy: "   " }), viaProxy)).toBe(false);
  });
  it("ignores the node and the proxy of the modes not picked", () => {
    expect(routeChanged(edit({ picked: 3, proxy: "socks5://x" }), direct)).toBe(false);
    expect(routeChanged(edit({ mode: "proxy", picked: 3 }), viaProxy)).toBe(false);
  });
});

describe("routeReady", () => {
  it("is always true for the direct way", () => {
    expect(routeReady(edit(), { mode: "proxy" })).toBe(true);
  });
  it("needs a node picked for the node mode", () => {
    expect(routeReady(edit({ mode: "node", picked: 1 }), { mode: "direct" })).toBe(true);
    expect(routeReady(edit({ mode: "node", picked: 0 }), { mode: "node", node_id: 1 })).toBe(false);
  });
  it("needs a proxy typed or one saved for the proxy mode", () => {
    expect(routeReady(edit({ mode: "proxy", proxy: "socks5://203.0.113.5:1080" }), { mode: "direct" })).toBe(true);
    expect(routeReady(edit({ mode: "proxy", proxy: " " }), { mode: "proxy", proxy: "socks5://203.0.113.5:1080" })).toBe(true);
    expect(routeReady(edit({ mode: "proxy", proxy: " " }), { mode: "direct" })).toBe(false);
    expect(routeReady(edit({ mode: "proxy" }), { mode: "proxy", proxy: "" })).toBe(false);
  });
});

describe("routeBody", () => {
  it("sends the node picked for the node mode", () => {
    expect(routeBody(edit({ mode: "node", picked: 3, proxy: "socks5://x" }))).toStrictEqual({ mode: "node", node_id: 3 });
  });
  it("sends the proxy trimmed, and none to keep the saved one", () => {
    expect(routeBody(edit({ mode: "proxy", picked: 3, proxy: "  socks5://203.0.113.5:1080 " }))).toStrictEqual({ mode: "proxy", proxy: "socks5://203.0.113.5:1080" });
    expect(routeBody(edit({ mode: "proxy", proxy: "   " }))).toStrictEqual({ mode: "proxy" });
  });
  it("sends the mode alone for the direct way", () => {
    expect(routeBody(edit({ picked: 3, proxy: "socks5://x" }))).toStrictEqual({ mode: "direct" });
  });
});

describe("fieldOrErrorText", () => {
  // Codes this version has no text for are said as they are.
  const refusal = (status: number, fields: Record<string, string>) => new ApiError(status, { detail: "refused", errors: Object.entries(fields).map(([field, code]) => ({ location: `body.${field}`, message: code })) });

  it("says the first field refused, whatever the status", () => {
    expect(fieldOrErrorText(refusal(422, { proxy: "test_proxy_refused", route: "test_route_refused" }))).toBe("test_proxy_refused");
    expect(fieldOrErrorText(refusal(500, { token: "test_token_refused" }))).toBe("test_token_refused");
  });
  it("keeps a field's refusal without words empty, not the error in words", () => {
    expect(fieldOrErrorText(refusal(422, { proxy: "" }))).toBe("");
  });
  it("says any other failure in words", () => {
    const failed = new ApiError(502, { detail: "tg_unreachable" });
    expect(fieldOrErrorText(failed)).toBe(errorText(failed));
    expect(fieldOrErrorText(refusal(422, {}))).toBe(errorText(refusal(422, {})));
    expect(fieldOrErrorText(new Error("boom"))).toBe(t("errors.generic"));
  });
});
