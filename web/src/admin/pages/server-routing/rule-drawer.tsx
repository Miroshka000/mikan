// A rule's form, in words and pickers rather than the core's syntax: where the connection goes,
// whose it is, where the node sends it, and the rule's name. A new rule goes last in its profile.
// The server checks the values and the chain of nodes a target makes; its refusals stand under
// the fields they name.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Info, TriangleAlert } from "lucide-react";
import { useId, type FormEvent } from "react";
import { qk, routingActions, useExitDns, useRoutingGeo } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { errorAt, looseErrors, onFormError } from "../../../lib/fields";
import { nodeLabel } from "../../../lib/node-label";
import { useDrawerForm } from "./drawer-form";
import { entryCount, hasDomains, hasTraffic, MAX_RULE_ENTRIES, parseTarget, ruleBody, ruleForm, ruleMatch, targetValue, withRule, type Profile, type Rule, type RuleForm, type RuleInput } from "./model";
import { useRoutingNames } from "./names";
import { optionGroup, type Choice } from "./parts";
import { DestinationFields, RULE_FIELDS, SourceFields, withoutErrorsOf, type SetField } from "./rule-fields";
import { ruleName, targetLabel, type Names } from "./text";

/** A way out by name, «(выкл.)» after one that is off. */
const offLabel = (name: string, enabled: boolean) => (enabled ? name : t("serverRouting.target.off", { name }));

/**
 * The ways out a rule may name, in the select's groups; one that is off says so, one that is
 * gone stays shown as it is. A function, not a component: the select reads its options from
 * its children as they are written.
 */
function targetOptions(names: Names, value: string) {
  const own: Choice[] = (["direct", "warp", "reject"] as const).map((w) => ({ value: w, label: t(`serverRouting.target.${w}`) }));
  const nodes = names.nodes.map((n) => ({ value: targetValue({ kind: "node", id: n.id }), label: offLabel(nodeLabel(n), n.enabled) }));
  const groups = names.groups.map((g) => ({ value: targetValue({ kind: "group", id: g.id }), label: offLabel(g.name, g.enabled) }));
  const outbounds = names.outbounds.map((o) => ({ value: targetValue({ kind: "ext", id: o.id }), label: offLabel(o.name, o.enabled) }));
  const current = parseTarget(value);
  const gone = current?.id !== undefined && ![...nodes, ...groups, ...outbounds].some((c) => c.value === value);
  return (
    <>
      <option value="" disabled>
        {t("serverRouting.target.choose")}
      </option>
      {optionGroup(t("serverRouting.target.own"), own)}
      {optionGroup(t("serverRouting.target.nodes"), nodes)}
      {optionGroup(t("serverRouting.target.groups"), groups)}
      {optionGroup(t("serverRouting.target.outbounds"), outbounds)}
      {current && gone ? (
        <option value={value} disabled>
          {targetLabel(current, names)}
        </option>
      ) : null}
    </>
  );
}

function TargetField({ id, form, set, names, error }: { id: string; form: RuleForm; set: SetField; names: Names; error?: string }) {
  return (
    <Field label={t("serverRouting.target.label")} htmlFor={id} hint={t("serverRouting.target.hint")} error={error}>
      <Select id={id} className="input" value={form.target} onChange={(e) => set("target", e.target.value)} aria-invalid={!!error}>
        {targetOptions(names, form.target)}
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

function useSaveRule(profile: Profile, rule: Rule | undefined, done: () => void, setErrors: (e: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (body: RuleInput) => (rule ? routingActions.updateRule({ profile: profile.id, rule: rule.id, body }) : routingActions.createRule({ profile: profile.id, body })),
    onSuccess: (r) => {
      if (rule) qc.setQueryData<Profile[]>(qk.routingProfiles, (old) => (old ? withRule(old, r) : old));
      toast.ok(rule ? t("serverRouting.rule.saved") : t("serverRouting.rule.created"));
      done();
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

export function RuleDrawer({ profile, rule, open, onClose }: { profile: Profile; rule?: Rule; open: boolean; onClose: () => void }) {
  const id = useId();
  const { form, setForm, errors, setErrors } = useDrawerForm(open ? String(rule?.id ?? "new") : null, () => ruleForm(rule));
  const save = useSaveRule(profile, rule, onClose, setErrors);
  const set: SetField = (key, value) => {
    setForm((f) => ({ ...f, [key]: value }));
    setErrors((e) => withoutErrorsOf(e, key));
  };
  const body = ruleBody(form);
  const ready = body !== null && entryCount(body.match) <= MAX_RULE_ENTRIES;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (body && ready) save.mutate(body);
  };
  const place = rule ? profile.rules.findIndex((r) => r.id === rule.id) + 1 : 0;
  return (
    <Drawer
      wide
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={rule ? ruleName(rule, place) : t("serverRouting.rule.newTitle")}
      meta={t("serverRouting.rule.meta", { profile: profile.name })}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending} disabled={!ready}>
          {rule ? t("common.save") : t("serverRouting.rules.add")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate>
        <RuleSections id={id} form={form} set={set} errors={errors} />
      </form>
    </Drawer>
  );
}
