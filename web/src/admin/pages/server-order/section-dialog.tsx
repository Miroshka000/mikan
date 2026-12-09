// A section of servers made or changed (#347): its name, the heading the clients see, and its
// prefix, which goes before its servers' names where there are no groups. Saved at once, apart
// from the order's draft.
import * as Dialog from "@radix-ui/react-dialog";
import { AnimatePresence, motion } from "motion/react";
import { useId, useState, type FormEvent } from "react";
import type { Schemas } from "../../../api/client";
import { sectionActions, useSectionMutation } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { formErrors, onFormError, withoutErrors } from "../../../lib/fields";
import { SECTION_NAME_MAX, SECTION_PREFIX_MAX, type Section } from "./model";

/** The dialog of a new section, or of section when it is given. It stays given while the dialog closes. */
export function SectionDialog({ open, section, onOpenChange }: { open: boolean; section?: Section; onOpenChange: (v: boolean) => void }) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" style={{ zIndex: 55 }} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount>
              <motion.div className="dialog glass-strong" initial={{ opacity: 0, scale: 0.96 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0, scale: 0.98 }} transition={{ duration: 0.18 }}>
                <Dialog.Title asChild>
                  <h2>{section ? t("serverOrder.sections.editTitle", { name: section.name }) : t("serverOrder.sections.newTitle")}</h2>
                </Dialog.Title>
                <Dialog.Description asChild>
                  <p className="muted mt-2 text-[13px]">{t("serverOrder.sections.about")}</p>
                </Dialog.Description>
                <SectionForm section={section} onDone={() => onOpenChange(false)} />
              </motion.div>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

/** What a change of section sends: the fields that changed. */
function changes(section: Section, body: Schemas["CreateSectionInputBody"]): Schemas["PatchSectionInputBody"] {
  return { ...(body.name !== section.name ? { name: body.name } : {}), ...(body.prefix !== section.prefix ? { prefix: body.prefix } : {}) };
}

/** A section's name and prefix; a refusal of either shows under it, any other one is a toast. */
function SectionForm({ section, onDone }: { section?: Section; onDone: () => void }) {
  const uid = useId();
  const toast = useToast();
  const [name, setName] = useState(section?.name ?? "");
  // Kept as typed, a space at its end too: it goes before the names as it is.
  const [prefix, setPrefix] = useState(section?.prefix ?? "");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const save = useSectionMutation((body: Schemas["CreateSectionInputBody"]) => (section ? sectionActions.update({ id: section.id, body: changes(section, body) }) : sectionActions.create(body)));
  const clean = name.trim();
  // The panel counts letters, an emoji flag as two; the input's maxLength would count it as four.
  const long = Array.from(prefix).length > SECTION_PREFIX_MAX;
  const ok = clean !== "" && !long && (!section || clean !== section.name || prefix !== section.prefix);
  const prefixError = errors.prefix ?? (long ? t("errors.api.section_prefix_too_long") : undefined);
  const send = (e: FormEvent) => {
    e.preventDefault();
    // React carries a submit through the portal to the forms around the dialog.
    e.stopPropagation();
    if (!ok || save.isPending) return;
    save.mutate(
      { name: clean, prefix },
      {
        onSuccess: (s) => {
          toast.ok(t(section ? "serverOrder.sections.saved" : "serverOrder.sections.created", { name: s.name }));
          onDone();
        },
        onError: (err) => onFormError(err, toast, (fields) => setErrors(formErrors(fields))),
      },
    );
  };
  return (
    <form onSubmit={send} noValidate className="mt-4 flex flex-col gap-4">
      <Field label={t("serverOrder.sections.name")} htmlFor={`${uid}-name`} hint={t("serverOrder.sections.nameHint")} error={errors.name}>
        <input
          id={`${uid}-name`}
          className="input"
          value={name}
          maxLength={SECTION_NAME_MAX}
          aria-invalid={!!errors.name}
          autoComplete="off"
          autoFocus
          onChange={(e) => {
            setName(e.target.value);
            setErrors(withoutErrors("name"));
          }}
        />
      </Field>
      <Field label={t("serverOrder.sections.prefix")} htmlFor={`${uid}-prefix`} hint={t("serverOrder.sections.prefixHint")} error={prefixError}>
        <input
          id={`${uid}-prefix`}
          className="input max-w-[200px]"
          value={prefix}
          aria-invalid={!!prefixError}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => {
            setPrefix(e.target.value);
            setErrors(withoutErrors("prefix"));
          }}
        />
      </Field>
      <div className="mt-2 flex justify-end gap-2">
        <Dialog.Close asChild>
          <Button variant="ghost">{t("common.cancel")}</Button>
        </Dialog.Close>
        <Button variant="primary" type="submit" loading={save.isPending} disabled={!ok}>
          {section ? t("common.save") : t("serverOrder.sections.add")}
        </Button>
      </div>
    </form>
  );
}
