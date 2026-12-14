// A rule's form, in words and pickers rather than the core's syntax: where the connection goes,
// whose it is, where the node sends it, and the rule's name. A new rule goes last in its profile;
// a copy starts with all its rule has, and may go to another profile. The server checks the
// values and the chain of nodes a target makes; its refusals stand under the fields they name.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Info, TriangleAlert } from "lucide-react";
import { useId, type FormEvent } from "react";
import { qk, routingActions, useExitDns, useRoutingGeo, useRoutingProfiles } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { errorAt, looseErrors, onFormError } from "../../../lib/fields";
import { useDrawerForm } from "./drawer-form";
import { entryCount, hasDomains, hasTraffic, MAX_RULE_ENTRIES, ruleBody, ruleForm, ruleMatch, withRule, type Profile, type Rule, type RuleForm, type RuleInput } from "./model";
import { useRoutingNames } from "./names";
import { DestinationFields, RULE_FIELDS, SourceFields, withoutErrorsOf, type SetField } from "./rule-fields";
import { targetChoices } from "./target-choices";
import { ruleName, type Names } from "./text";

// The chains of nodes a way out makes are known to the servers' map, which reads every node's
// cascade; the form does not, so it offers the ways out without issues and the server's
// refusal stands under the field.
function TargetField({ id, form, set, names, error }: { id: string; form: RuleForm; set: SetField; names: Names; error?: string }) {
  return (
    <Field label={t("serverRouting.target.label")} htmlFor={id} hint={t("serverRouting.target.hint")} error={error}>
      <Select id={id} className="input" value={form.target} onChange={(e) => set("target", e.target.value)} aria-invalid={!!error}>
        <option value="" disabled>
          {t("serverRouting.target.choose")}
        </option>
        {targetChoices(names, form.target)}
      </Select>
    </Field>
  );
}

/** The rule's name, its note, whether it is on, and whether its conditions are turned around. */
function AboutFields({ id, form, set, errors }: { id: string; form: RuleForm; set: SetField; errors: Record<string, string> }) {
  const conditions = hasTraffic(ruleMatch(form));
  return (
    <>
      <SwitchRow label={t("serverRouting.rule.invert")} sub={conditions ? t("serverRouting.rule.invertHint") : t("serverRouting.rule.invertNone")} warn={!!errorAt(errors, "match.invert")} checked={form.invert} onChange={(v) => set("invert", v)} disabled={!conditions && !form.invert} />
      <SwitchRow label={t("serverRouting.rule.enabled")} sub={t("serverRouting.rule.enabledHint")} checked={form.enabled} onChange={(v) => set("enabled", v)} />
      <Field label={t("serverRouting.rule.name")} htmlFor={`${id}-name`} hint={t("serverRouting.rule.nameHint")} error={errorAt(errors, "name")}>
        <input id={`${id}-name`} className="input" value={form.name} maxLength={64} autoComplete="off" onChange={(e) => set("name", e.target.value)} aria-invalid={!!errorAt(errors, "name")} />
      </Field>
      <Field label={t("serverRouting.rule.note")} htmlFor={`${id}-note`} error={errorAt(errors, "note")}>
        <textarea id={`${id}-note`} className="input min-h-[64px] py-2" value={form.note} maxLength={500} onChange={(e) => set("note", e.target.value)} aria-invalid={!!errorAt(errors, "note")} />
      </Field>
    </>
  );
}

/** The notes above the form: what the server refused with no field to put it under, too many entries, a node that will sniff the names itself. */
function FormNotes({ form, errors }: { form: RuleForm; errors: Record<string, string> }) {
  const dns = useExitDns();
  const match = ruleMatch(form);
  const count = entryCount(match);
  return (
    <>
      <Refusals list={looseErrors(errors, RULE_FIELDS)} className="mt-4" />
      {count > MAX_RULE_ENTRIES ? (
        <p className="banner err mt-4" role="alert">
          <TriangleAlert size={16} className="shrink-0" aria-hidden /> {t("errors.api.routing_match_entries", { value: MAX_RULE_ENTRIES })}
        </p>
      ) : null}
      {hasDomains(match) && dns.data && !dns.data.sniff ? (
        <p className="banner mt-4" role="status">
          <Info size={16} className="shrink-0" aria-hidden /> {t("serverRouting.rule.sniffHint")}
        </p>
      ) : null}
    </>
  );
}

/** A rule saved: the changes of a saved one, or a new one (a copy too) last in profile `into`. */
function useSaveRule(profile: Profile, rule: Rule | undefined, done: (r: Rule) => void, setErrors: (e: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ into, body }: { into: number; body: RuleInput }) => (rule ? routingActions.updateRule({ profile: profile.id, rule: rule.id, body }) : routingActions.createRule({ profile: into, body })),
    onSuccess: (r) => {
      if (rule) qc.setQueryData<Profile[]>(qk.routingProfiles, (old) => (old ? withRule(old, r) : old));
      toast.ok(rule ? t("serverRouting.rule.saved") : t("serverRouting.rule.created"));
      done(r);
    },
    onError: (e) => onFormError(e, toast, setErrors),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

/** The sections of the form: where the connection goes, whose it is, where it goes out, the rule itself. */
function RuleSections({ id, form, set, errors }: { id: string; form: RuleForm; set: SetField; errors: Record<string, string> }) {
  const names = useRoutingNames();
  const geo = useRoutingGeo();
  return (
    <>
      <FormNotes form={form} errors={errors} />
      <section className="dr-sec">
        <h3>{t("serverRouting.rule.where")}</h3>
        <p className="mb-3 text-xs text-[var(--ink-500)]">{t("serverRouting.rule.whereHint")}</p>
        <DestinationFields form={form} set={set} errors={errors} geo={{ geosite: !!geo.data?.geosite.loaded, geoip: !!geo.data?.geoip.loaded }} />
      </section>
      <section className="dr-sec">
        <h3>{t("serverRouting.rule.whose")}</h3>
        <p className="mb-3 text-xs text-[var(--ink-500)]">{t("serverRouting.rule.whoseHint")}</p>
        <SourceFields form={form} set={set} errors={errors} />
      </section>
      <section className="dr-sec">
        <h3>{t("serverRouting.rule.out")}</h3>
        <TargetField id={`${id}-target`} form={form} set={set} names={names} error={errorAt(errors, "target_id") ?? errorAt(errors, "target_kind")} />
      </section>
      <section className="dr-sec">
        <AboutFields id={id} form={form} set={set} errors={errors} />
      </section>
    </>
  );
}

/** The profile a copy goes to, last in it: the one of its rule, or another. */
function IntoField({ id, profiles, value, onChange }: { id: string; profiles: readonly Profile[]; value: number; onChange: (id: number) => void }) {
  return (
    <section className="dr-sec">
      <Field label={t("serverRouting.rule.into")} htmlFor={id} hint={t("serverRouting.rule.intoHint")}>
        <Select id={id} className="input" value={value} onChange={(e) => onChange(Number(e.target.value))}>
          {profiles.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </Select>
      </Field>
    </section>
  );
}

/** The drawer's title: a saved rule's name, a copy's, or a new rule's; place is the rule's (or the copied one's) in the profile. */
function titleOf(rule: Rule | undefined, copy: Rule | undefined, place: number): string {
  if (rule) return ruleName(rule, place);
  return copy ? t("serverRouting.rule.copyTitle", { name: ruleName(copy, place) }) : t("serverRouting.rule.newTitle");
}

/** The rule's form, and the profile a new rule goes to: its own, unless a copy is sent to another. */
type DrawerForm = RuleForm & { into: number };

/**
 * A saved rule of profile to change, a new one, or a copy of one of its rules: copy starts the
 * form with all that rule has. onAdded hears of a new rule saved (a copy too), in whichever
 * profile it went.
 */
export function RuleDrawer({ profile, rule, copy, open, onClose, onAdded }: { profile: Profile; rule?: Rule; copy?: Rule; open: boolean; onClose: () => void; onAdded?: (r: Rule) => void }) {
  const id = useId();
  const profiles = useRoutingProfiles();
  const opened = open ? (rule ? String(rule.id) : copy ? `copy:${copy.id}` : "new") : null;
  const { form, setForm, errors, setErrors } = useDrawerForm<DrawerForm>(opened, () => ({ ...ruleForm(rule ?? copy), into: profile.id }));
  const save = useSaveRule(
    profile,
    rule,
    (r) => {
      onClose();
      if (!rule) onAdded?.(r);
    },
    setErrors,
  );
  const set: SetField = (key, value) => {
    setForm((f) => ({ ...f, [key]: value }));
    setErrors((e) => withoutErrorsOf(e, key));
  };
  const body = ruleBody(form);
  const ready = body !== null && entryCount(body.match) <= MAX_RULE_ENTRIES;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (body && ready) save.mutate({ into: form.into, body });
  };
  const base = rule ?? copy;
  const place = base ? profile.rules.findIndex((r) => r.id === base.id) + 1 : 0;
  // The profile the rule is in, or the one its copy goes to.
  const where = profiles.data?.find((p) => p.id === form.into) ?? profile;
  return (
    <Drawer
      wide
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={titleOf(rule, copy, place)}
      meta={t("serverRouting.rule.meta", { profile: where.name })}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending} disabled={!ready}>
          {rule ? t("common.save") : t("serverRouting.rules.add")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate>
        {copy && profiles.data && profiles.data.length > 1 ? <IntoField id={`${id}-into`} profiles={profiles.data} value={form.into} onChange={(v) => setForm((f) => ({ ...f, into: v }))} /> : null}
        <RuleSections id={id} form={form} set={set} errors={errors} />
      </form>
    </Drawer>
  );
}
