// The installations of before in the window of consent (spec §16.7): what they could do in v2 beside what
// the version asks for instead, and whether it gets their data.
import type { ReactNode } from "react";
import { Disclosure } from "../../components/layout";
import { t } from "../../i18n";
import { bytes, num } from "../../lib/format";
import { same } from "../../lib/draft";
import type { ConsentWindow } from "./addon-consent-model";
import { dataChoices, dataChosen, erasedBy, mayGive, type DataChoice, type Previous } from "./addon-previous-model";

const PROTOCOL_V3 = 3;

const standOf = (p: Previous): string => t(`addonConsent.previous.${p.removed ? "removed" : p.protocol === PROTOCOL_V3 ? "otherKey" : "stopped"}`);

/** Whose data there are and how much, why some cannot be given, and what of the rights of v2 became what. */
export function PreviousFacts({ w }: { w: ConsentWindow }) {
  if (w.previous.length === 0) return null;
  return (
    <section>
      <h3 className="mb-2 font-semibold">{t("addonConsent.previous.title")}</h3>
      <ul className="space-y-3">
        {w.previous.map((p) => (
          <li key={p.iid} className="break-words">
            <bdi className="font-medium">{p.iid}</bdi>
            <span className="text-[var(--ink-500)]">
              {" "}
              <span className="mono text-xs">{p.ref}</span>
              {p.version ? ` · v${p.version}` : null} · {standOf(p)}
            </span>
            <p>{keptText(p)}</p>
            <p className={mayGive(p) ? "text-[var(--ink-500)]" : "text-[var(--honey-600)]"}>{p.reason ? t(`addonConsent.previous.reason.${p.reason}`) : p.proof === "none" ? null : t(`addonConsent.previous.proof.${p.proof}`)}</p>
            <RightsOfBefore p={p} w={w} />
          </li>
        ))}
      </ul>
    </section>
  );
}

function keptText(p: Previous): string {
  const size = t("addonConsent.previous.keeps", { size: bytes(p.kv_bytes) });
  return p.grant_keys > 0 ? `${size}, ${t("addonConsent.previous.grantKeys", { n: num(p.grant_keys) })}` : size;
}

/** For reference alone: what the version may do is in its permissions, which the admin approves anew. */
function RightsOfBefore({ p, w }: { p: Previous; w: ConsentWindow }) {
  if (p.rights.length === 0) return null;
  return (
    <Disclosure title={t("addonConsent.previous.rights")}>
      <ul className="space-y-3">
        {p.rights.map((r) => {
          const asked = w.scopes.filter((s) => r.scopes.includes(s.scope));
          return (
            <li key={r.right} className="break-words">
              <p>
                <span className="font-medium">{r.was || r.right}</span>
                <span className="text-[var(--ink-500)]"> → {asked.length > 0 ? asked.map((s) => s.title).join(", ") : t("addonConsent.previous.notAsked")}</span>
              </p>
              {r.changes ? <p className="text-xs text-[var(--ink-500)]">{r.changes}</p> : null}
            </li>
          );
        })}
      </ul>
    </Disclosure>
  );
}

type ChoiceProps = { id: string; w: ConsentWindow; said: DataChoice | undefined; disabled: boolean; onChange: (choice: DataChoice) => void };

/** What becomes of the data. An unsigned addon that takes the name of another waits for the admin's word, with nothing chosen for him. */
export function PreviousChoice({ id, w, said, disabled, onChange }: ChoiceProps) {
  const choices = dataChoices(w.previous);
  if (choices.length === 0) return null;
  const chosen = dataChosen(w.previous, said);
  const erased = erasedBy(w.previous, chosen);
  return (
    <fieldset className="mt-4 min-w-0 rounded-2xl border border-[var(--hairline)] p-4" role="radiogroup">
      <legend className="px-1 font-medium">{t("addonConsent.previous.choice")}</legend>
      {choices.map((choice) => (
        <label key={JSON.stringify(choice)} className="mb-3 flex items-start gap-2">
          <input type="radio" name={`${id}-previous`} className="mt-0.5 shrink-0" checked={same(choice, chosen)} disabled={disabled} onChange={() => onChange(choice)} />
          <span className="min-w-0 flex-1 break-words">{typeof choice === "object" ? <GiveText p={w.previous.find((p) => p.iid === choice.from)} w={w} /> : t(`addonConsent.previous.${choice}`)}</span>
        </label>
      ))}
      {erased ? (
        <p className="text-[var(--honey-600)]" role="status">
          {t("addonConsent.previous.erases", { iid: erased })}
        </p>
      ) : null}
    </fieldset>
  );
}

/** Where the data can go from the new build. A process of the admin's own is not behind the proxy: the hosts it names hold it to nothing. */
function sendsText({ runtime, egress }: ConsentWindow): string {
  if (runtime.type === "external") return t("addonConsent.previous.sendsAnywhere");
  return egress.length > 0 ? t("addonConsent.previous.sends", { hosts: egress.join(", ") }) : t("addonConsent.previous.sendsNowhere");
}

/** What of the installation does not go with its data. An official addon gets its settings too, the provider's keys among them. */
function lostOf({ protocol, proof }: Previous): "v2" | "v3" | "catalog" {
  if (protocol === PROTOCOL_V3) return "v3";
  return proof === "catalog" ? "catalog" : "v2";
}

/** The data beside where the new build can send them: the two together are what the admin decides on. */
function GiveText({ p, w }: { p: Previous | undefined; w: ConsentWindow }): ReactNode {
  if (!p) return null;
  return (
    <>
      {t("addonConsent.previous.give", { iid: p.iid, size: bytes(p.kv_bytes) })}
      <span className="block text-xs text-[var(--ink-500)]">{sendsText(w)}</span>
      <span className="block text-xs text-[var(--ink-500)]">{t(`addonConsent.previous.lost.${lostOf(p)}`)}</span>
    </>
  );
}
