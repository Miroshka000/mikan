import type { FormEvent } from "react";
import type { Schemas } from "../../../api/client";
import { CardHead, FormActions } from "../../../components/layout";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors } from "../../../lib/fields";
import { useSaveSettings } from "./shared";
import { linksHost, movedLinks, typedMoveHost } from "./sub-move-model";

type Settings = Schemas["SettingsView"];

const moveForm = (s: Settings) => ({ sub_move_host: s.sub_move_host, sub_fallback_host: s.sub_fallback_host });

// Every subscription moves to another address without new links: the apps that read the move
// headers take the user's link at the new address once it gives the subscription, and keep the
// spare one for when theirs stops answering (serve.MoveHeader, serve.FallbackHeader).
export function SubMoveCard({ s }: { s: Settings }) {
  const save = useSaveSettings();
  const { draft: form, setDraft: setForm, dirty, reset } = useDraft(moveForm(s));
  const errors = fieldErrors(save.error);
  const current = linksHost(s.sub_base_url);
  const port = (() => {
    try {
      return new URL(s.sub_base_url).port || "443";
    } catch {
      return "443";
    }
  })();
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      { sub_move_host: typedMoveHost(form.sub_move_host), sub_fallback_host: typedMoveHost(form.sub_fallback_host) },
      { onSuccess: (v) => setForm(commit(moveForm(v), form)) },
    );
  };
  // The hint says where the links lead at the address typed; with nothing typed, what to type.
  const hint = (typed: string, otherwise: string) => {
    const link = movedLinks(s.sub_base_url, typed);
    return link ? t("settings.subMove.leadsTo", { link }) : otherwise;
  };
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.subMove.title")} sub={t("settings.subMove.sub")} />
        {s.sub_base_url ? null : <p className="banner info mb-3 text-xs">{t("settings.subMove.noLinks")}</p>}
        <Field label={t("settings.subMove.field")} htmlFor="s-sub-move" hint={hint(form.sub_move_host, t("settings.subMove.hint", { port }))} error={errors.sub_move_host}>
          <input
            id="s-sub-move"
            className="input mono max-w-[360px]"
            value={form.sub_move_host}
            onChange={(e) => setForm((f) => ({ ...f, sub_move_host: e.target.value }))}
            maxLength={260}
            placeholder="sub.example.net"
            aria-invalid={!!errors.sub_move_host}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
        {current && typedMoveHost(form.sub_move_host) !== current ? (
          <div className="-mt-1 mb-4">
            <Button variant="ghost" type="button" size="sm" onClick={() => setForm((f) => ({ ...f, sub_move_host: current }))}>
              {t("settings.subMove.now", { host: current })}
            </Button>
          </div>
        ) : null}
        <Field label={t("settings.subMove.fallback")} htmlFor="s-sub-fallback" hint={hint(form.sub_fallback_host, t("settings.subMove.fallbackHint"))} error={errors.sub_fallback_host}>
          <input
            id="s-sub-fallback"
            className="input mono max-w-[360px]"
            value={form.sub_fallback_host}
            onChange={(e) => setForm((f) => ({ ...f, sub_fallback_host: e.target.value }))}
            maxLength={260}
            placeholder="spare.example.org"
            aria-invalid={!!errors.sub_fallback_host}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
        <p className="text-xs text-[var(--ink-500)]">{t("settings.subMove.note")}</p>
        <FormActions dirty={dirty} saving={save.isPending} onReset={reset} />
      </form>
    </section>
  );
}
