import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import { targetChoices } from "./target-choices";
import type { Names } from "./text";

const names = {
  nodes: [
    { id: 1, name: "NL", local: false, enabled: true },
    { id: 2, name: "DE", local: false, enabled: false },
  ],
  groups: [{ id: 5, name: "EU", enabled: false }],
  outbounds: [{ id: 9, name: "Proxy", enabled: true }],
} as unknown as Names;

/** The options a select gets, as "label|disabled". */
function options(value: string, issueOf?: Parameters<typeof targetChoices>[2]): string[] {
  const html = renderToStaticMarkup(createElement("select", { value, onChange: () => undefined }, targetChoices(names, value, issueOf)));
  return [...html.matchAll(/<option value="([^"]*)"( disabled="")?[^>]*>([^<]*)<\/option>/g)].map((m) => `${m[1]}=${m[3]}${m[2] ? "|off" : ""}`);
}

describe("the ways out a rule may name", () => {
  it("say which are off", () => {
    const shown = options("node:1");
    expect(shown).toContain(`node:2=${t("serverRouting.target.off", { name: "DE" })}`);
    expect(shown).toContain(`group:5=${t("serverRouting.target.off", { name: "EU" })}`);
    expect(shown).toContain("ext:9=Proxy");
    expect(shown).toContain(`direct=${t("serverRouting.target.direct")}`);
  });

  it("disable one the server would refuse, saying why instead of that it is off", () => {
    const shown = options("node:1", (to) => (to.kind === "node" && to.id === 2 ? "выключена" : null));
    expect(shown).toContain("node:2=DE · выключена|off");
    expect(shown).toContain("node:1=NL");
  });

  it("keep a way out that is gone as it is saved, not to be picked again", () => {
    expect(options("group:7").at(-1)).toMatch(/^group:7=.+\|off$/);
    expect(options("node:1").some((o) => o.endsWith("|off"))).toBe(false);
  });
});
