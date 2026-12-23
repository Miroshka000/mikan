// The payment methods of protocol v3 without their screen: whether a buyer is offered one and why not,
// what a refused switch says, and the names of the methods in the history of payments.
import { ApiError, apiCodeText, codeText, type Schemas } from "../../api/client";
import type { PaymentMethod } from "../../api/hooks/payment-methods";
import { t, tMaybe } from "../../i18n";
import { localized } from "../../lib/localized";
import { fieldOf, formOf, refusalOf, secretPath, titleOf, type AddonSettings } from "./addon-settings-v3-model";
import type { CatalogV3 } from "./addons-catalog-v3-model";
import { addonName } from "./payment-addons";

type Standing = { tone: "ok" | "warn" | "off"; text: string; why: string };

/** Whether a buyer is offered the method, and why not. One that is on and does not answer is no working one. */
export function standingOf(m: Pick<PaymentMethod, "enabled" | "available" | "reason">): Standing {
  if (m.available) return { tone: "ok", text: t("paymentMethod.state.available"), why: t("paymentMethod.availableText") };
  const why = m.reason ? t(`paymentMethod.reason.${m.reason}`) : "";
  return m.enabled ? { tone: "warn", text: t("paymentMethod.state.hidden"), why } : { tone: "off", text: t("paymentMethod.state.off"), why };
}

/** Whether the switch may be moved: off always, on once nothing but the switch itself is in the way. */
export const canSwitch = (m: Pick<PaymentMethod, "enabled" | "reason">): boolean => m.enabled || !m.reason || m.reason === "off";

const secretTitle = (settings: AddonSettings | undefined, name: string): string =>
  settings && Object.hasOwn(settings.secrets, name) ? localized(settings.secrets[name]?.title, name) : name;

/** What is not filled in, by the titles of the form; the names alone until it is read. */
export function missingOf(m: Pick<PaymentMethod, "missing">, settings: AddonSettings | undefined): string[] {
  const form = settings ? formOf(settings) : null;
  return m.missing.map((name) => {
    const field = fieldOf(form, name);
    return field ? titleOf(field, name) : secretTitle(settings, name);
  });
}

/** What the last failure of the adapter was; a code of its own as it is. */
export function failureText({ code, host = "" }: NonNullable<PaymentMethod["last_error"]>): string {
  return tMaybe(`paymentMethod.failure.${code}`, { host }) ?? apiCodeText(code);
}

/** Why the method is not switched: what to mend in the form, a line each, or else what to say once. */
export type SwitchRefusal = { lines: string[]; said: string };

export function switchRefusalOf(e: unknown, settings: AddonSettings | undefined): SwitchRefusal {
  if (e instanceof ApiError && e.detail === "settings_changed") return { lines: [], said: t("paymentMethod.changed") };
  const form = settings ? formOf(settings) : null;
  const secrets = new Map(Object.keys(settings?.secrets ?? {}).map((name) => [secretPath(name), secretTitle(settings, name)]));
  const lines = Object.entries(refusalOf(e).errors).map(([path, text]) => (path ? `${secrets.get(path) ?? titleOf(fieldOf(form, path), path)}: ${text}` : text));
  if (e instanceof ApiError && e.fields.enabled) lines.push(e.fields.enabled);
  return { lines, said: lines.length > 0 ? "" : codeText(e) };
}

// The history of payments.

const ADAPTER = "addon:";

/** What the names of the adapters come from: the methods of v3, the adapters of v1, and the catalog of v3 for one that is removed. */
export type AdapterNames = { methods?: readonly Pick<PaymentMethod, "iid" | "name">[]; v1?: Schemas["AddonsView"]; catalog?: CatalogV3 };

/** An official addon keeps the name of its ref as its id, installed or not (v3auth, IIDCandidates). */
const OFFICIAL = "getmikan/";

/** A payment's provider as the admin knows it; an adapter by its own name, a removed one too. */
export function providerName(provider: string, names: AdapterNames): string {
  if (!provider.startsWith(ADAPTER)) return tMaybe(`payments.providers.${provider}`) ?? provider;
  const id = provider.slice(ADAPTER.length);
  const known = names.methods?.find((m) => m.iid === id) ?? names.catalog?.addons.find((a) => a.kind === "catalog" && a.ref === OFFICIAL + id);
  return known ? localized(known.name, id) : addonName(id, names.v1);
}

/** The adapters that are there, of both protocols, each once: those of v3 first. */
export function adapterProviders({ methods = [], v1 }: AdapterNames): string[] {
  return [...new Set([...methods.map((m) => m.iid), ...(v1?.installed.map((a) => a.id) ?? [])].map((id) => ADAPTER + id))];
}

/** Whether a payment went through an adapter that is no longer there, which only a catalog can name. */
export const hasRemoved = (providers: readonly string[], names: AdapterNames): boolean => {
  const present = adapterProviders(names);
  return providers.some((p) => p.startsWith(ADAPTER) && !present.includes(p));
};
