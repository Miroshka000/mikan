// A rule's form, in words and pickers rather than the core's syntax: where the connection goes,
// whose it is, where the node sends it, and the rule's name. A new rule goes last in its profile.
// The server checks the values and the chain of nodes a target makes; its refusals stand under
// the fields they name.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Info, TriangleAlert } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { useExitDns, qk, routingActions, useRoutingGeo } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { onFormError } from "../../../lib/fields";
import { entryCount, errorAt, hasConditions, hasDomains, MAX_RULE_ENTRIES, parseTarget, ruleBody, ruleForm, ruleMatch, withRule, type Profile, type Rule, type RuleForm, type RuleInput } from "./model";
import { useRoutingNames } from "./names";
import { ErrorNotes } from "./parts";
import { DestinationFields, SourceFields, unplacedErrors, withoutErrorsOf, type SetField } from "./rule-fields";
import { nodeName, ruleName, targetLabel, type Names } from "./text";

/**
 * The ways out a rule may name, in the select's groups; one that is off says so, one that is
 * gone stays shown as it is. A function, not a component: the select reads its options from
 * its children as they are written.
 */
function targetOptions(names: Names, value: string) {
  const off = (name: string, enabled: boolean) => (enabled ? name : t("serverRouting.target.off", { name }));
  const current = parseTarget(value);
  const known = [...names.nodes.map((n) => `node:${n.id}`), ...names.groups.map((g) => `group:${g.id}`), ...names.outbounds.map((o) => `ext:${o.id}`)];
  return (
    <>
      <option value="" disabled>
        {t("serverRouting.target.choose")}
      </option>
      <optgroup label={t("serverRouting.target.own")}>
        <option value="direct">{t("serverRouting.target.direct")}</option>
        <option value="warp">{t("serverRouting.target.warp")}</option>
        <option value="reject">{t("serverRouting.target.reject")}</option>
      </optgroup>
      {names.nodes.length ? (
        <optgroup label={t("serverRouting.target.nodes")}>
          {names.nodes.map((n) => (
            <option key={n.id} value={`node:${n.id}`}>
              {off(nodeName(names.nodes, n.id), n.enabled)}
            </option>
          ))}
        </optgroup>
      ) : null}
      {names.groups.length ? (
        <optgroup label={t("serverRouting.target.groups")}>
          {names.groups.map((g) => (
            <option key={g.id} value={`group:${g.id}`}>
              {off(g.name, g.enabled)}
            </option>
          ))}
        </optgroup>
      ) : null}
      {names.outbounds.length ? (
        <optgroup label={t("serverRouting.target.outbounds")}>
          {names.outbounds.map((o) => (
            <option key={o.id} value={`ext:${o.id}`}>
              {off(o.name, o.enabled)}
            </option>
          ))}
        </optgroup>
      ) : null}
      {current && current.id !== undefined && !known.includes(value) ? (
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
  const conditions = hasConditions(ruleMatch(form));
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
      <ErrorNotes list={unplacedErrors(errors)} />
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

export function RuleDrawer({ profile, rule, open, onClose }: { profile: Profile; rule?: Rule; open: boolean; onClose: () => void }) {
  const id = useId();
  const names = useRoutingNames();
  const geo = useRoutingGeo();
  const [form, setForm] = useState(() => ruleForm(rule));
  const [errors, setErrors] = useState<Record<string, string>>({});
  // The form starts over each time it opens, on the rule it opens for.
  const opened = open ? String(rule?.id ?? "new") : "";
  const [was, setWas] = useState(opened);
  if (opened !== was) {
    setWas(opened);
    if (opened) {
      setForm(ruleForm(rule));
      setErrors({});
    }
  }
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
      </form>
    </Drawer>
  );
}
