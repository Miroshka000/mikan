// What a save of the settings form of an addon sends, and that it is of the form the admin filled in.
import type { Schemas } from "../../api/client";
import { same } from "../../lib/draft";
import type { Reauth } from "../reauth-fields";
import { declaredSecrets, secretsToSend, type EnteredSecrets } from "./addon-secrets-v3-model";
import { formOf, readForm, type AddonSettings, type DraftFields, type FormErrors, type WaitingHost } from "./addon-settings-v3-model";

/** What a save goes with besides the values: the hosts the admin approves and his word over the addon's problems. */
export type Attempt = { hosts: WaitingHost[]; force: boolean };

/**
 * The form as the admin filled it in, over the settings it was opened with. `partial`: its required
 * fields may be left empty, as the panel lets those of a payment method that is off; what an object of
 * the form requires is still asked for.
 */
export type FilledForm = { base: AddonSettings; draft: DraftFields; entered: EnteredSecrets; partial?: boolean };

/** Whether view is no longer what the form was opened with: another save, other fields, or a secret that goes elsewhere. */
export const isOtherForm = (view: AddonSettings, base: AddonSettings): boolean => view.rev !== base.rev || !same(view.form, base.form) || !same(declaredSecrets(view), declaredSecrets(base));

type Save = { body: Schemas["AddonSettingsSaveInputBody"] } | { errors: FormErrors };

/**
 * A save of the form, or what is wrong with it. None once the form is another than it was opened with,
 * whichever button asks: a secret was entered for the hosts the admin read of then. The builds are those
 * of the last answer, whose form is the one filled in; of a build this tab has not heard of the panel
 * tells itself.
 */
export function saveOf(view: AddonSettings, { base, draft, entered, partial }: FilledForm, { hosts, force }: Attempt, reauth?: Reauth): Save | undefined {
  if (isOtherForm(view, base)) return undefined;
  const form = formOf(base) ?? {};
  const { values, errors } = readForm(partial ? { ...form, required: [] } : form, draft);
  if (Object.keys(errors).length > 0) return { errors };
  return {
    body: {
      values,
      rev: base.rev,
      builds: view.builds,
      secrets: secretsToSend(entered),
      approve_hosts: [...new Set(hosts.map((h) => h.host))],
      force,
      password: reauth?.password || undefined,
      totp: reauth?.totp || undefined,
    },
  };
}
