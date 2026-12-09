// The section of servers an address for clients is in (#347): the heading the clients see its
// server under, or none. The sections themselves are made in «Порядок в подписке».
import type { QueryClient } from "@tanstack/react-query";
import { ApiError, errorText } from "../../../api/client";
import { qk, useSections } from "../../../api/hooks";
import { Select } from "../../../components/select";
import { Field, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";

/** The pick of a section (0: none); a section deleted meanwhile shows as none, as the panel has it then. */
export function HostSectionField({ uid, value, onChange, error }: { uid: string; value: number; onChange: (id: number) => void; error?: string }) {
  const sections = useSections();
  const label = t("inbounds.hosts.section");
  if (!sections.data) {
    return (
      <Field label={label} error={error ?? (sections.isError ? errorText(sections.error) : undefined)}>
        {sections.isError ? null : <Skeleton style={{ height: 36, maxWidth: 320 }} />}
      </Field>
    );
  }
  const list = sections.data;
  if (list.length === 0 && !value) {
    return (
      <Field label={label} hint={t("inbounds.hosts.sectionNone")} error={error}>
        {null}
      </Field>
    );
  }
  const known = list.some((s) => s.id === value);
  return (
    <Field label={label} htmlFor={`${uid}-section`} hint={t("inbounds.hosts.sectionHint")} error={error}>
      <Select id={`${uid}-section`} className="input max-w-[320px]" value={String(known ? value : 0)} onChange={(e) => onChange(Number(e.target.value))} aria-invalid={!!error}>
        <option value="0">{t("inbounds.hosts.sectionNoneOption")}</option>
        {list.map((s) => (
          <option key={s.id} value={String(s.id)}>
            {s.name}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/**
 * The form without the section picked in it (sent; undefined: none was) once the panel saved it
 * or refused it as deleted elsewhere: the field shows the address's section from the list, and a
 * later save leaves it as it is then, so a change made in «Порядок в подписке» since stays. A
 * pick made after the save stays.
 */
export const unpicked =
  (sent: number | undefined) =>
  <T extends { section?: number }>(v: T): T =>
    sent !== undefined && v.section === sent ? { ...v, section: undefined } : v;

/** Whether e refuses the section picked as deleted elsewhere; the sections are read again then, for the field to offer those there are. */
export function sectionGone(qc: QueryClient, e: unknown): boolean {
  if (!(e instanceof ApiError) || e.codes["section_id"] !== "section_not_found") return false;
  void qc.invalidateQueries({ queryKey: qk.sections });
  return true;
}
