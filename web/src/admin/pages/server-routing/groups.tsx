// «Группы выхода»: ways out a node's core picks from (GRP-<id>), named by the rules like a node
// or a proxy. fallback takes the first member that answers, url-test the quickest, load-balance
// spreads the connections; the members go in the order of preference.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Copy, Layers, Pencil, Plus, Trash2, X } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { errorText } from "../../../api/client";
import { qk, routingActions, useRoutingGroups, useRoutingMutation } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { QueryBoundary } from "../../../components/query";
import { Select } from "../../../components/select";
import { Switch, SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, EmptyState, Field, Pill, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { errorAt, looseErrors, onFormError } from "../../../lib/fields";
import { moved } from "../../../lib/reorder";
import { openedOf, useDrawerForm } from "./drawer-form";
import { groupBody, groupCopy, groupForm, groupNumbers, INTERVAL, MAX_GROUP_MEMBERS, memberValue, parseMember, TOLERANCE, type Balance, type Group, type GroupForm, type Strategy } from "./model";
import { useRoutingNames } from "./names";
import { optionGroup, RemoveConfirm, type Choice } from "./parts";
import { memberLabel, membersText, type Names } from "./text";

const STRATEGIES: Strategy[] = ["fallback", "url-test", "load-balance"];
const BALANCES: Balance[] = ["consistent-hashing", "round-robin", "sticky-sessions"];
/** The fields of the body the form shows the refusals of. */
const GROUP_FIELDS = ["name", "strategy", "members", "test_url", "interval_sec", "tolerance_ms"];

/** A new group that starts as a copy of a saved one. */
type CopyOf = { copy: Group };
/** What the drawer is open for: a saved group, a new one, or a copy of one; null while it is closed. */
type Editing = Group | "new" | CopyOf | null;

const isCopy = (e: Editing): e is CopyOf => e !== null && e !== "new" && "copy" in e;
/** The saved group the drawer changes: none for a new one, a copy too. */
const savedOf = (e: Editing): Group | undefined => (e === null || e === "new" || isCopy(e) ? undefined : e);

export function GroupsTab() {
  const groups = useRoutingGroups();
  const names = useRoutingNames();
  const [editing, setEditing] = useState<Editing>(null);
  const [removing, setRemoving] = useState<Group | null>(null);
  const remove = useRoutingMutation((g: Group) => routingActions.removeGroup(g.id));
  return (
    <section className="card glass">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-[720px] text-[13px] text-[var(--ink-600)]">{t("serverRouting.groups.intro")}</p>
        <Button size="sm" variant="primary" onClick={() => setEditing("new")}>
          <Plus size={16} aria-hidden /> {t("serverRouting.groups.add")}
        </Button>
      </div>
      <QueryBoundary query={groups} pending={<Skeleton style={{ height: 120 }} />}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={Layers} title={t("serverRouting.groups.emptyTitle")} text={t("serverRouting.groups.emptyText")} />
          ) : (
            <ul className="row-list" aria-label={t("serverRouting.tabs.groups")}>
              {list.map((g) => (
                <li key={g.id} className="py-3">
                  <GroupRow group={g} names={names} onEdit={() => setEditing(g)} onCopy={() => setEditing({ copy: g })} onRemove={() => setRemoving(g)} />
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <GroupDrawer editing={editing} names={names} onClose={() => setEditing(null)} />
      <RemoveConfirm item={removing} title={(g) => t("serverRouting.groups.deleteTitle", { name: g.name })} text={t("serverRouting.groups.deleteText")} remove={remove} onClose={() => setRemoving(null)} />
    </section>
  );
}

function GroupRow({ group: g, names, onEdit, onCopy, onRemove }: { group: Group; names: Names; onEdit: () => void; onCopy: () => void; onRemove: () => void }) {
  const toast = useToast();
  const switching = useRoutingMutation((enabled: boolean) => routingActions.updateGroup({ id: g.id, body: { ...groupBody(groupForm(g)), enabled } }));
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-3">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="truncate text-[14px] font-semibold">{g.name}</span>
          <Pill tone="off">{t(`serverRouting.groups.strategy.${g.strategy}`)}</Pill>
          <span className="mono text-xs text-[var(--ink-500)]">GRP-{g.id}</span>
        </div>
        <p className="mt-1 text-xs text-[var(--ink-600)]">{g.members.length ? membersText(g, names) : t("serverRouting.groups.noMembers")}</p>
      </div>
      <Switch checked={g.enabled} disabled={switching.isPending} label={t("serverRouting.groups.enabled", { name: g.name })} onChange={(v) => switching.mutate(v, { onError: (e) => toast.error(errorText(e)) })} />
      <button type="button" className="icon-btn" aria-label={t("serverRouting.groups.edit", { name: g.name })} title={t("serverRouting.groups.edit", { name: g.name })} onClick={onEdit}>
        <Pencil size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" aria-label={t("serverRouting.groups.copy", { name: g.name })} title={t("serverRouting.groups.copy", { name: g.name })} onClick={onCopy}>
        <Copy size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" aria-label={t("serverRouting.groups.delete", { name: g.name })} title={t("serverRouting.groups.delete", { name: g.name })} onClick={onRemove}>
        <Trash2 size={16} aria-hidden />
      </button>
    </div>
  );
}

/** The ways out a group may take as members that it has not yet, by the select's groups: WARP and straight out, nodes, external proxies. */
function memberOptions(names: Names, taken: readonly string[]) {
  const free = (list: Choice[]) => list.filter((c) => !taken.includes(c.value));
  return [
    optionGroup(t("serverRouting.groups.memberGroup.own"), free((["direct", "warp"] as const).map((w) => ({ value: w, label: t(`serverRouting.target.${w}`) })))),
    optionGroup(t("serverRouting.groups.memberGroup.nodes"), free(names.nodes.map((n) => ({ value: memberValue({ kind: "node", id: n.id }), label: memberLabel({ kind: "node", id: n.id }, names) })))),
    optionGroup(t("serverRouting.groups.memberGroup.outbounds"), free(names.outbounds.map((o) => ({ value: memberValue({ kind: "ext", id: o.id }), label: o.name })))),
  ];
}

/** A member at its place, moved a place up or down, or taken out. */
function MemberRow({ name, place, last, onMove, onRemove }: { name: string; place: number; last: boolean; onMove: (step: -1 | 1) => void; onRemove: () => void }) {
  return (
    <li>
      <span className="num w-5 text-xs text-[var(--ink-500)]">{place}</span>
      <span className="min-w-0 flex-1 truncate">{name}</span>
      <button type="button" className="icon-btn" disabled={place === 1} aria-label={t("serverRouting.groups.memberUp", { name })} onClick={() => onMove(-1)}>
        <ArrowUp size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" disabled={last} aria-label={t("serverRouting.groups.memberDown", { name })} onClick={() => onMove(1)}>
        <ArrowDown size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" aria-label={t("filters.rules.removeName", { name })} onClick={onRemove}>
        <X size={16} aria-hidden />
      </button>
    </li>
  );
}

function MembersField({ value, onChange, names, error }: { value: string[]; onChange: (v: string[]) => void; names: Names; error?: string }) {
  const id = useId();
  const options = memberOptions(names, value);
  const label = (m: string) => {
    const p = parseMember(m);
    return p ? memberLabel(p, names) : m;
  };
  return (
    <Field label={t("serverRouting.groups.members")} htmlFor={id} hint={t("serverRouting.groups.membersHint")} error={error}>
      {value.length ? (
        <ol className="rt-members">
          {value.map((m, i) => (
            <MemberRow key={m} name={label(m)} place={i + 1} last={i === value.length - 1} onMove={(step) => onChange(moved(value, i, step))} onRemove={() => onChange(value.filter((x) => x !== m))} />
          ))}
        </ol>
      ) : null}
      <Select id={id} className="input mt-2" value="" disabled={value.length >= MAX_GROUP_MEMBERS || options.every((o) => o === null)} onChange={(e) => e.target.value && onChange([...value, e.target.value])}>
        <option value="" disabled>
          {t("serverRouting.groups.addMember")}
        </option>
        {options}
      </Select>
    </Field>
  );
}

/** How the group checks its members: the address, how often, and what each strategy takes besides. */
function CheckFields({ id, form, set, errors }: { id: string; form: GroupForm; set: (p: Partial<GroupForm>) => void; errors: Record<string, string> }) {
  const wrong = groupNumbers(form);
  return (
    <>
      <Field label={t("serverRouting.groups.testURL")} htmlFor={`${id}-url`} hint={t("serverRouting.groups.testURLHint")} error={errors.test_url}>
        <input id={`${id}-url`} className="input mono" value={form.testURL} placeholder="https://www.gstatic.com/generate_204" spellCheck={false} autoComplete="off" maxLength={512} onChange={(e) => set({ testURL: e.target.value })} aria-invalid={!!errors.test_url} />
      </Field>
      <Field label={t("serverRouting.groups.interval")} htmlFor={`${id}-interval`} hint={t("serverRouting.groups.intervalHint", { min: INTERVAL.min })} error={wrong.interval ? t("serverRouting.groups.intervalBad", { min: INTERVAL.min, max: INTERVAL.max }) : errors.interval_sec}>
        <input id={`${id}-interval`} className="input max-w-[160px]" inputMode="numeric" value={form.interval} placeholder="300" onChange={(e) => set({ interval: e.target.value })} aria-invalid={wrong.interval} />
      </Field>
      {form.strategy === "url-test" ? (
        <Field label={t("serverRouting.groups.tolerance")} htmlFor={`${id}-tolerance`} hint={t("serverRouting.groups.toleranceHint")} error={wrong.tolerance ? t("serverRouting.groups.toleranceBad", { max: TOLERANCE.max }) : errors.tolerance_ms}>
          <input id={`${id}-tolerance`} className="input max-w-[160px]" inputMode="numeric" value={form.tolerance} placeholder="50" onChange={(e) => set({ tolerance: e.target.value })} aria-invalid={wrong.tolerance} />
        </Field>
      ) : null}
      {form.strategy === "load-balance" ? (
        <Field label={t("serverRouting.groups.balance")} htmlFor={`${id}-lb`}>
          <Select id={`${id}-lb`} className="input" value={form.balance || "consistent-hashing"} onChange={(e) => set({ balance: e.target.value as Balance })}>
            {BALANCES.map((b) => (
              <option key={b} value={b}>
                {t(`serverRouting.groups.balanceOf.${b}`)}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
    </>
  );
}

/** A group saved: the changes of a saved one, or a new one (a copy too). */
function useSaveGroup(saved: Group | undefined, done: () => void, setErrors: (e: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (form: GroupForm) => (saved ? routingActions.updateGroup({ id: saved.id, body: groupBody(form) }) : routingActions.createGroup(groupBody(form))),
    onSuccess: (g) => {
      toast.ok(t("serverRouting.groups.saved", { name: g.name }));
      done();
    },
    onError: (e) => onFormError(e, toast, setErrors),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

/** The drawer's title: a saved group's name, a copy's, or a new group's. */
const titleOf = (e: Editing): string => (isCopy(e) ? t("serverRouting.groups.copyTitle", { name: e.copy.name }) : (savedOf(e)?.name ?? t("serverRouting.groups.newTitle")));

function GroupDrawer({ editing, names, onClose }: { editing: Editing; names: Names; onClose: () => void }) {
  const id = useId();
  const saved = savedOf(editing);
  const opened = isCopy(editing) ? `copy:${editing.copy.id}` : openedOf(editing);
  // A copy starts from its group's settings, under a name the groups have not taken.
  const { form, setForm, errors, setErrors } = useDrawerForm(opened, () => (isCopy(editing) ? groupCopy(editing.copy, names.groups) : groupForm(saved)));
  const save = useSaveGroup(saved, onClose, setErrors);
  const set = (p: Partial<GroupForm>) => setForm((f) => ({ ...f, ...p }));
  const wrong = groupNumbers(form);
  const ready = !!form.name.trim() && form.members.length > 0 && !wrong.interval && !wrong.tolerance;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) save.mutate(form);
  };
  return (
    <Drawer
      open={editing !== null}
      onOpenChange={(v) => !v && onClose()}
      title={titleOf(editing)}
      meta={saved ? `GRP-${saved.id}` : undefined}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending} disabled={!ready}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} className="pt-5" noValidate>
        <Refusals list={looseErrors(errors, GROUP_FIELDS)} />
        <Field label={t("serverRouting.groups.name")} htmlFor={`${id}-name`} error={errors.name}>
          <input id={`${id}-name`} className="input" value={form.name} maxLength={64} autoComplete="off" onChange={(e) => set({ name: e.target.value })} aria-invalid={!!errors.name} />
        </Field>
        <Field label={t("serverRouting.groups.strategyLabel")} hint={t(`serverRouting.groups.strategyHint.${form.strategy}`)} error={errors.strategy}>
          <Segmented<Strategy> label={t("serverRouting.groups.strategyLabel")} value={form.strategy} onChange={(v) => set({ strategy: v })} options={STRATEGIES.map((s) => ({ value: s, label: t(`serverRouting.groups.strategy.${s}`) }))} />
        </Field>
        <MembersField value={form.members} onChange={(members) => set({ members })} names={names} error={errorAt(errors, "members")} />
        <CheckFields id={id} form={form} set={set} errors={errors} />
        <SwitchRow label={t("serverRouting.groups.on")} sub={t("serverRouting.groups.onHint")} checked={form.enabled} onChange={(v) => set({ enabled: v })} />
      </form>
    </Drawer>
  );
}
