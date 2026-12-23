// The secrets of an addon of protocol v3 (spec §9.3) in the panel's answers: the panel tells whether
// each has a value and since when, never the value.
import type { Schemas } from "../client";

type SecretFields = Schemas["AddonSettingsView"]["secrets"];
type EnteredSecrets = Schemas["AddonSettingsSaveInputBody"]["secrets"];

/** The secrets as a save of those entered leaves them: one with a text has a value since `at`, one with null has none. */
export function withSavedSecrets(secrets: SecretFields, entered: EnteredSecrets, at: string | undefined): SecretFields {
  if (!entered) return secrets;
  return Object.fromEntries(
    Object.entries(secrets).map(([name, secret]) => {
      if (!Object.hasOwn(entered, name)) return [name, secret];
      const isSet = entered[name] !== null;
      return [name, { ...secret, state: isSet ? "set" : "unset", set_at: isSet ? at : undefined }];
    }),
  );
}
