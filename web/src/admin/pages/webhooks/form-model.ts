// The form of an address as its drawer edits it: what an opening starts it from, when it can be
// saved, and the body of the save.
import { t } from "../../../i18n";
import type { Webhook } from "./common";

/** The form's fields: the name, where the events go, every event or those picked, and the two switches. */
export type WebhookForm = { name: string; url: string; all: boolean; picked: Set<string>; enabled: boolean; allowLocal: boolean };

/** What a save sends, for a new address and a changed one alike. */
export type WebhookBody = { name: string; url: string; events: string[]; enabled: boolean; allow_local: boolean };

/** The form as an opening starts it: the address as the list had it, or a new one, on and told of every event. */
export function formOf(edited: Webhook | null): WebhookForm {
  return {
    name: edited?.name ?? "",
    url: edited?.url ?? "",
    all: !edited || edited.events.length === 0,
    picked: new Set(edited?.events ?? []),
    enabled: edited?.enabled ?? true,
    allowLocal: edited?.allow_local ?? false,
  };
}

/** Whether the form can be saved: a name, an address, and every event or at least one picked. */
export function canSave(form: WebhookForm): boolean {
  return form.name.trim() !== "" && form.url.trim() !== "" && (form.all || form.picked.size > 0);
}

/** The body of the save: the name and the address trimmed, and no events for every event. */
export function webhookBody(form: WebhookForm): WebhookBody {
  return { name: form.name.trim(), url: form.url.trim(), events: form.all ? [] : [...form.picked], enabled: form.enabled, allow_local: form.allowLocal };
}

/** What the field of the events says is wrong: the API's refusal, else that none is picked from the list. */
export function eventsError(form: WebhookForm, refused: string | undefined): string | undefined {
  return refused ?? (!form.all && form.picked.size === 0 ? t("webhooks.eventsNone") : undefined);
}
