import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import { NO_CHOICES, withScope, type OfferedScope, type ScopeDraft } from "./addon-consent-model";
import { ScopeList } from "./addon-consent-scopes";

const CONTACTS = "Sees the subscriptions of its contacts";
const SELECTORS = [
  { objects: "contacts", title: "contacts of the addon" },
  { objects: "all", title: "all of them" },
];
const READ: OfferedScope = { scope: "users:read", title: "Read", text: CONTACTS, why: "", danger: "sens", given: true, optional: true, objects: "contacts", counts_as: "all", selectors: SELECTORS, limits: [{ name: "actions_per_day", title: "Actions", unit: "actions", value: 10, max: 20 }] };

const render = (s: OfferedScope, change?: ScopeDraft) =>
  renderToStaticMarkup(createElement(ScopeList, { choosing: { id: "x", w: { scopes: [s] }, draft: change ? withScope(NO_CHOICES, s.scope, change) : NO_CHOICES, errors: {}, disabled: false, change: () => undefined } }));

describe("a permission of a change of the grant", () => {
  const FIXED = { ...READ, textsOf: "given" } as const;
  const now = t("addonInstall.edit.textOf.given", { text: CONTACTS });

  it.each<[string, ScopeDraft]>([
    ["other objects", { objects: "all" }],
    ["another budget", { limits: { actions_per_day: "20" } }],
  ])("has its text and level told as those of now after %s", (_, change) => {
    const html = render(FIXED, change);
    expect(html).toContain(now);
    expect(html).toContain(t("addonInstall.edit.unassessed"));
    expect(html).not.toContain(t("addonConsent.danger.sens"));
    expect(html).not.toContain(t("addonConsent.countsAs", { objects: "all of them" }));
  });

  it("has them as they are while its choice is that of now", () => {
    for (const html of [render(FIXED), render(FIXED, { objects: "contacts", limits: { actions_per_day: "10" } })]) {
      expect(html).toContain(t("addonConsent.danger.sens"));
      expect(html).not.toContain(now);
    }
  });

  it("is left alone in the window of consent, whose texts follow the choice", () => {
    expect(render(READ, { objects: "all" })).toContain(t("addonConsent.danger.sens"));
  });
});
