import { Check } from "lucide-react";
import type { UseQueryResult } from "@tanstack/react-query";
import type { Tariff } from "../../../api/client";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Button, Field, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { tariffSummary } from "../tariffs/card-model";
import { BatchNameFields } from "./batch-names";
import { BatchResult } from "./batch-result";
import { useCreateUser, type CreateUser } from "./drawer-state";
import type { Draft } from "./model";
import { OverTariff, Placement } from "./spec-fields";
import { TemplateBar } from "./template-bar";

/**
 * A new client, or a batch of them under one name pattern: a template of clients fills the
 * form, and what the form holds is saved as a template. One client is opened as soon as it is
 * made, its link copied; a batch shows every client it made with the links to hand out.
 * Mounted anew at each opening (useRecordDrawer): the form starts empty.
 */
export function CreateUserDrawer({ open, onClose, onClosed, onCreated }: { open: boolean; onClose: () => void; onClosed: () => void; onCreated: (id: number) => void }) {
  const f = useCreateUser(onCreated);
  const { mode, made, setMade, create, batch, countOk, n } = f;
  const footer = made ? (
    <>
      <Button variant="ghost" onClick={() => setMade(null)}>
        {t("userCreate.batchAgain")}
      </Button>
      <Button variant="primary" onClick={onClose}>
        {t("userCreate.batchClose")}
      </Button>
    </>
  ) : (
    <DrawerFooter form="create-user" onCancel={onClose} loading={create.isPending || batch.isPending}>
      <Check size={18} aria-hidden /> {mode === "one" ? t("userCreate.submit") : t("userCreate.submitMany", { n: countOk ? n : 0 })}
    </DrawerFooter>
  );
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={made ? t("userCreate.batchTitle") : t("userCreate.title")}
      meta={made ? undefined : mode === "one" ? t("userCreate.meta") : t("userCreate.metaMany")}
      footer={footer}
    >
      {made ? <BatchResult users={made} /> : <CreateUserForm f={f} />}
    </Drawer>
  );
}

/** The form of the drawer: one client or a batch, the template, the names, the tariff and what goes over it. */
function CreateUserForm({ f }: { f: CreateUser }) {
  const { tariffs, mode, setMode, setErrors, picked, pick, form, setDraft, tariff, errors, submit } = f;
  return (
    <div className="flex flex-col gap-4 pt-5">
      <Segmented
        label={t("userCreate.mode")}
        value={mode}
        onChange={(m) => {
          setMode(m);
          setErrors({});
        }}
        block
        options={[
          { value: "one", label: t("userCreate.modeOne") },
          { value: "many", label: t("userCreate.modeMany") },
        ]}
      />
      {/* Out of the form: the template's own dialog is a form of its own. */}
      <TemplateBar picked={picked} onPick={pick} draft={form} />
      <form id="create-user" onSubmit={submit} className="flex flex-col gap-4" noValidate>
        <div>
          <CreateNames f={f} />
          <TariffChoice tariffs={tariffs} draft={form} setDraft={setDraft} error={errors.tariff_id} />
        </div>
        <div>
          <OverTariff draft={form} setDraft={setDraft} tariff={tariff} error={errors.expires_at} />
          <Placement draft={form} setDraft={setDraft} errors={errors} />
        </div>
      </form>
    </div>
  );
}

/** The names: the one client's with a contact of theirs, or a batch's count, first number and pattern. */
function CreateNames({ f }: { f: CreateUser }) {
  const { errors, form, setDraft, namesChanged } = f;
  if (f.mode === "one") {
    return (
      <>
        <Field label={t("userCreate.name")} htmlFor="nu-name" hint={t("userCreate.nameHint")} error={errors.name}>
          <input id="nu-name" className="input" placeholder={t("userCreate.namePlaceholder")} value={f.name} onChange={(e) => f.setName(e.target.value)} aria-invalid={!!errors.name} maxLength={100} autoFocus autoComplete="off" />
        </Field>
        <Field label={t("userCreate.contact")} htmlFor="nu-contact" hint={t("userCreate.contactHint")}>
          <input id="nu-contact" className="input" placeholder="@telegram" value={f.contact} onChange={(e) => f.setContact(e.target.value)} maxLength={100} autoComplete="off" />
        </Field>
      </>
    );
  }
  return (
    <BatchNameFields
      count={f.count}
      start={f.start}
      pattern={form.pattern}
      errors={errors}
      onCount={(v) => {
        f.setCount(v);
        namesChanged();
      }}
      onStart={(v) => {
        f.setStart(v);
        namesChanged();
      }}
      onPattern={(pattern) => {
        setDraft((d) => ({ ...d, pattern }));
        namesChanged();
      }}
    />
  );
}

/** The tariff of the new client: one of those offered, each with what it gives and its price. */
function TariffChoice({ tariffs, draft, setDraft, error }: { tariffs: UseQueryResult<Tariff[]>; draft: Draft; setDraft: CreateUser["setDraft"]; error?: string }) {
  return (
    <Field label={t("userCreate.tariff")} error={error} hint={t("userCreate.tariffHint")}>
      {tariffs.isPending ? (
        <div className="grid grid-cols-2 gap-2">
          <Skeleton style={{ height: 76, borderRadius: 16 }} />
          <Skeleton style={{ height: 76, borderRadius: 16 }} />
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2" role="radiogroup" aria-label={t("userCreate.tariff")}>
          <button
            type="button"
            role="radio"
            aria-checked={draft.tariffId === null}
            className="opt"
            onClick={() => setDraft((d) => ({ ...d, tariffId: null, wait: undefined }))}
          >
            <span className="font-semibold">{t("userCreate.noTariff")}</span>
            <span className="text-xs text-[var(--ink-500)]">{t("userCreate.noTariffSub")}</span>
          </button>
          {(tariffs.data ?? []).map((tr) => (
            <button
              key={tr.id}
              type="button"
              role="radio"
              aria-checked={draft.tariffId === tr.id}
              className="opt"
              // Another tariff has a word of its own on the wait and reset strategy.
              onClick={() => setDraft((d) => ({ ...d, tariffId: tr.id, wait: undefined, resetStrategy: undefined }))}
            >
              <span className="font-semibold">{tr.name}</span>
              <span className="text-xs text-[var(--ink-500)]">{tariffSummary(tr)}</span>
              {tr.price_label ? <span className="mt-1 text-[13px] font-medium text-[var(--mikan-700)]">{tr.price_label}</span> : null}
            </button>
          ))}
        </div>
      )}
    </Field>
  );
}
