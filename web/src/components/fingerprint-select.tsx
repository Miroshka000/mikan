// The TLS fingerprint picker: the profiles every app knows, the recommended ones first and the
// outdated ones apart, or an own one typed in. Under it, a line on what the choice sends, and
// for an outdated one a warning with a way back.
import { TriangleAlert } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { fingerprintLabel, fingerprintNotes, isKnownFingerprint, OUTDATED_FINGERPRINTS, RECOMMENDED_FINGERPRINTS, validFingerprint, type FingerprintNotesOf } from "../lib/fingerprints";
import { Select } from "./select";

const OWN = "__own";

type Props = {
  id: string;
  value: string;
  onChange: (v: string) => void;
  defaultLabel?: string;
  defaultFp?: string;
  shared?: string;
  own?: boolean;
  className?: string;
  disabled?: boolean;
  invalid?: boolean;
  onValid?: (ok: boolean) => void;
};

/**
 * value "" means the inherited default when defaultLabel is given; defaultFp is what that
 * default sends, when the panel knows it (the shared one). shared is the panel's shared
 * fingerprint where the picker is not it: an outdated pick is put back to it ("" when the
 * picker inherits it), else to Chrome. own: false leaves out the own value (an external
 * proxy takes the list only). onValid reports whether an own value has the right shape, so
 * the form can refuse to save.
 */
export function FingerprintSelect({ id, value, onChange, defaultLabel, defaultFp, shared, own = true, className, disabled, invalid, onValid }: Props) {
  const ownMode = useOwnMode(value, own);
  const bad = ownMode.on && !validFingerprint(value);
  useVerdict(bad, onValid);
  const notes = fingerprintNotes(value, ownMode.on, { defaultLabel, defaultFp, shared });
  const noted = notes.about !== "" || notes.outdated || notes.sharedOutdated !== "";
  return (
    <div>
      <Select
        id={id}
        className={className ?? "input max-w-[320px]"}
        value={ownMode.on ? OWN : value}
        onChange={(e) => {
          ownMode.set(e.target.value === OWN);
          onChange(e.target.value === OWN ? "" : e.target.value);
        }}
        aria-invalid={invalid || bad}
        aria-describedby={noted ? `${id}-about` : undefined}
        disabled={disabled}
      >
        {defaultLabel !== undefined ? <option value="">{defaultLabel}</option> : null}
        {options(own)}
      </Select>
      {noted ? <FingerprintNotes id={`${id}-about`} notes={notes} onChange={disabled ? undefined : onChange} /> : null}
      {ownMode.on ? <OwnInput value={value} onChange={onChange} bad={bad} disabled={disabled} /> : null}
    </div>
  );
}

/** The list in its two groups, and the own value when the picker takes one. Elements, not a component: the select reads its options from its children. */
function options(own: boolean) {
  return (
    <>
      <optgroup label={t("fingerprints.recommended")}>
        {RECOMMENDED_FINGERPRINTS.map((fp) => (
          <option key={fp} value={fp}>
            {fingerprintLabel(fp)}
          </option>
        ))}
      </optgroup>
      <optgroup label={t("fingerprints.outdated")}>
        {OUTDATED_FINGERPRINTS.map((fp) => (
          <option key={fp} value={fp}>
            {fingerprintLabel(fp)}
          </option>
        ))}
      </optgroup>
      {own ? <option value={OWN}>{t("settings.fpOwn")}</option> : null}
    </>
  );
}

/**
 * Whether the own field is open. An unknown value from outside opens it; only the list closes
 * it, so typing "chrome120" does not snap back to Chrome halfway.
 */
function useOwnMode(value: string, allowed: boolean) {
  const [on, set] = useState(allowed && value !== "" && !isKnownFingerprint(value));
  useEffect(() => {
    if (allowed && value !== "" && !isKnownFingerprint(value)) set(true);
  }, [value, allowed]);
  return { on, set };
}

/**
 * Tells the form whether the own value has the right shape. The picker leaving the screen
 * (another tab of the form) must not leave its verdict behind: a field that is not shown
 * cannot block saving. The parent may hand a new callback on every render: the verdict
 * follows bad alone.
 */
function useVerdict(bad: boolean, onValid: ((ok: boolean) => void) | undefined) {
  const tell = useRef(onValid);
  useEffect(() => {
    tell.current = onValid;
  });
  useEffect(() => {
    tell.current?.(!bad);
    return () => tell.current?.(true);
  }, [bad]);
}

/** What the choice sends; for an outdated one a warning and, when the picker can be changed, the way back. */
function FingerprintNotes({ id, notes, onChange }: { id: string; notes: FingerprintNotesOf; onChange?: (v: string) => void }) {
  return (
    <div id={id} className="mt-1.5 max-w-[520px] text-xs">
      {notes.about ? <p className="text-[var(--ink-500)]">{notes.about}</p> : null}
      {notes.outdated ? (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[var(--honey-600)]" role="status">
          <span className="inline-flex items-start gap-1.5">
            <TriangleAlert size={14} aria-hidden className="mt-px shrink-0" />
            <span>{t("fingerprints.warn")}</span>
          </span>
          {onChange ? (
            <button type="button" className="link-btn text-xs" onClick={() => onChange(notes.back)}>
              {notes.back === "" ? t("fingerprints.useShared") : t("fingerprints.useOne", { fp: fingerprintLabel(notes.back) })}
            </button>
          ) : null}
        </div>
      ) : null}
      {notes.sharedOutdated ? (
        <p className="mt-1.5 inline-flex items-start gap-1.5 text-[var(--honey-600)]" role="status">
          <TriangleAlert size={14} aria-hidden className="mt-px shrink-0" />
          <span>{t("fingerprints.sharedOutdated", { fp: fingerprintLabel(notes.sharedOutdated) })}</span>
        </p>
      ) : null}
    </div>
  );
}

/** The own value, typed in: a uTLS profile name the list leaves out. */
function OwnInput({ value, onChange, bad, disabled }: { value: string; onChange: (v: string) => void; bad: boolean; disabled?: boolean }) {
  const shown = bad && value !== "";
  return (
    <div className="mt-2">
      <input
        className="input mono max-w-[320px]"
        value={value}
        onChange={(e) => onChange(e.target.value.trim())}
        placeholder="chrome120"
        maxLength={32}
        spellCheck={false}
        autoComplete="off"
        aria-label={t("settings.fpOwn")}
        aria-invalid={bad}
        disabled={disabled}
      />
      <p className={`mt-1 text-xs ${shown ? "text-[var(--berry-600)]" : "text-[var(--ink-500)]"}`} role={shown ? "alert" : undefined}>
        {shown ? t("settings.fpOwnBad") : t("settings.fpOwnHint")}
      </p>
    </div>
  );
}
