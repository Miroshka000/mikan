import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import type { Webhook } from "./common";
import { canSave, eventsError, formOf, webhookBody, type WebhookForm } from "./form-model";

// The fields the form reads; the rest of a view does not matter to it.
const saved = (edit: Partial<Webhook> = {}) => ({ id: 4, name: "CRM", url: "https://crm.example.com/hook", events: ["payment.paid", "user.created"], enabled: false, allow_local: true, ...edit }) as Webhook;

/** A new address's form, named and with an address, and `edit` made. */
const form = (edit: Partial<WebhookForm> = {}): WebhookForm => ({ ...formOf(null), name: "CRM", url: "https://crm.example.com/hook", ...edit });

describe("formOf", () => {
  it("starts a new address blank, on, told of every event and kept from local addresses", () => {
    expect(formOf(null)).toStrictEqual({ name: "", url: "", all: true, picked: new Set(), enabled: true, allowLocal: false });
  });
  it("starts from the address being changed", () => {
    expect(formOf(saved())).toStrictEqual({ name: "CRM", url: "https://crm.example.com/hook", all: false, picked: new Set(["payment.paid", "user.created"]), enabled: false, allowLocal: true });
  });
  it("takes an address with no events for one told of every event", () => {
    expect(formOf(saved({ events: [] }))).toMatchObject({ all: true, picked: new Set() });
  });
});

describe("canSave", () => {
  it("needs a name and an address, blanks aside", () => {
    expect(canSave(form())).toBe(true);
    expect(canSave(form({ name: "  " }))).toBe(false);
    expect(canSave(form({ url: " " }))).toBe(false);
  });
  it("needs every event or at least one picked", () => {
    expect(canSave(form({ all: false }))).toBe(false);
    expect(canSave(form({ all: false, picked: new Set(["node.down"]) }))).toBe(true);
    expect(canSave(form({ all: true, picked: new Set() }))).toBe(true);
  });
});

describe("webhookBody", () => {
  it("sends the name and the address trimmed, with the switches", () => {
    expect(webhookBody(form({ name: " CRM ", url: " https://crm.example.com/hook\t", enabled: false, allowLocal: true }))).toStrictEqual({
      name: "CRM",
      url: "https://crm.example.com/hook",
      events: [],
      enabled: false,
      allow_local: true,
    });
  });
  it("sends no events for every event, whatever was picked before", () => {
    expect(webhookBody(form({ all: true, picked: new Set(["node.down"]) })).events).toEqual([]);
  });
  it("sends the events picked, in the order they were picked", () => {
    expect(webhookBody(form({ all: false, picked: new Set(["user.created", "node.down"]) })).events).toEqual(["user.created", "node.down"]);
  });
});

describe("eventsError", () => {
  it("says the API's refusal first, an empty one too", () => {
    expect(eventsError(form({ all: false }), "unknown event")).toBe("unknown event");
    expect(eventsError(form({ all: false }), "")).toBe("");
  });
  it("asks for an event while none is picked from the list", () => {
    expect(eventsError(form({ all: false }), undefined)).toBe(t("webhooks.eventsNone"));
  });
  it("says nothing for every event or some picked", () => {
    expect(eventsError(form({ all: true }), undefined)).toBeUndefined();
    expect(eventsError(form({ all: false, picked: new Set(["node.down"]) }), undefined)).toBeUndefined();
  });
});
