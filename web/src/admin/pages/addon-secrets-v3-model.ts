// The secrets in the settings form of an addon of protocol v3 apart from their look. Their values go
// one way: what the admin enters is sent with the save, and only what he touched. The panel checks it
// (setting_… at body.secrets.<name>) and never gives a value back.
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { ago } from "../../lib/format";
import { localized } from "../../lib/localized";
import { fieldOf, formOf, titleOf, type AddonSettings } from "./addon-settings-v3-model";

export type SecretField = Schemas["AddonSecretField"];

/** The secrets the admin touched and has not saved: a new value, or null for one to clear. */
export type EnteredSecrets = Record<string, string | null>;

/** The secrets of the form. The panel gives them by name: the author's order is not kept. */
export const secretsOf = (view: AddonSettings): [string, SecretField][] => Object.entries(view.secrets);

export const enteredOf = (entered: Readonly<EnteredSecrets>, name: string): string | null | undefined => (Object.hasOwn(entered, name) ? entered[name] : undefined);

/** A change of one secret. An emptied field is an untouched one: null alone clears what is saved. */
export function withSecret(entered: Readonly<EnteredSecrets>, name: string, value: string | null): EnteredSecrets {
  const others = Object.entries(entered).filter(([other]) => other !== name);
  return Object.fromEntries(value === "" ? others : [...others, [name, value]]);
}

/** What a save sends of the secrets: nothing at all when none is touched. */
export const secretsToSend = (entered: Readonly<EnteredSecrets>): EnteredSecrets | undefined => (Object.keys(entered).length > 0 ? { ...entered } : undefined);

/**
 * What the secrets are for, without whether they are set. While the admin fills them in, an update may
 * send one of them to another host: what he entered was not for that.
 */
export const declaredSecrets = (view: AddonSettings) => secretsOf(view).map(([name, { state: _state, set_at: _setAt, ...declared }]) => [name, declared]);

/**
 * A pasted text of several lines (a private key), undefined for any other. A field of one line drops
 * the breaks without a word, and the key would be saved broken.
 */
export function pastedLines(text: string): string | undefined {
  const lines = text.trim().replace(/\r\n?/g, "\n");
  return lines.includes("\n") ? lines : undefined;
}

export const isOfLines = (value: string | null | undefined): value is string => !!value?.includes("\n");

type StateLine = { tone: "ok" | "warn" | "off"; text: string };

/** How a secret stands: as it is saved, or what the save will do to it. */
export function stateOf(secret: SecretField, entered: string | null | undefined): StateLine {
  if (entered === null) return { tone: "warn", text: t("addonSettings.secrets.willClear") };
  if (entered !== undefined) return { tone: "warn", text: t("addonSettings.secrets.willSet") };
  if (secret.state === "reenter") return { tone: "warn", text: t("addonSettings.secrets.reenter") };
  if (secret.state === "unset") return { tone: "off", text: t("addonSettings.secrets.unset") };
  return { tone: "ok", text: secret.set_at ? t("addonSettings.secrets.setAt", { when: ago(secret.set_at) }) : t("addonSettings.secrets.set") };
}

/** What stands under a secret: the author's help, where the panel sends it, who sees it, and what for. */
export function secretHints(view: AddonSettings, secret: SecretField): string[] {
  const form = formOf(view);
  const fields = secret.host_fields.map((name) => titleOf(fieldOf(form, name), name));
  return [
    localized(secret.description, ""),
    secret.hosts.length > 0 ? t("addonSettings.secrets.hosts", { hosts: secret.hosts.join(", ") }) : "",
    fields.length > 0 ? t("addonSettings.secrets.hostFields", { fields: fields.join(", ") }) : "",
    secret.addon_reads ? t("addonSettings.secrets.addonReads") : "",
    secret.for_update ? t("addonSettings.secrets.forUpdate") : "",
    secret.state === "reenter" ? t("addonSettings.secrets.reenterHint") : "",
  ].filter(Boolean);
}
