import type { Schemas } from "../../../api/client";

/**
 * What the import card shows of its job: the error code of a failed one ("" when it gave none,
 * undefined while it has not failed), a finished check's previews of the panel's users and of the
 * bot's accounts, and an import's reports of them in whatever state it is.
 */
export function jobOutcome(st: Schemas["JobState"] | undefined) {
  const checked = st?.mode === "preview" && st.state === "done";
  const imported = st?.mode === "import";
  return {
    failure: st?.state === "failed" ? (st.error ?? "") : undefined,
    preview: checked ? st.preview : undefined,
    botPreview: checked ? st.bot_preview : undefined,
    report: imported ? st.report : undefined,
    botReport: imported ? st.bot_report : undefined,
  };
}
