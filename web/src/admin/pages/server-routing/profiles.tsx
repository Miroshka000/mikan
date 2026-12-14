// «Профили правил»: the profiles in a list and the one picked with its rules in order. A
// profile goes to the nodes in «Назначение на ноды»; its rules run there one after another,
// after the node's own REJECT rules and before its cascade and WARP. The address keeps the
// profile shown and a rule whose form is open.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ListOrdered, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import type { Schemas } from "../../../api/client";
import { qk, routingActions, useRoutingMutation, useRoutingProfiles } from "../../../api/hooks";
import { CardHead } from "../../../components/layout";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { QueryBoundary } from "../../../components/query";
import { useToast } from "../../../components/toast";
import { Button, EmptyState, Field, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { onFormError } from "../../../lib/fields";
import type { RoutingAddress } from "../../search";
import { openedOf, useDrawerForm } from "./drawer-form";
import type { Profile, Rule } from "./model";
import { useRoutingNames } from "./names";
import { RemoveConfirm } from "./parts";
import { RuleDrawer } from "./rule-drawer";
import { RuleList } from "./rules";
import { nodeName, type Names } from "./text";

type Go = (a: RoutingAddress) => void;

/** The profile being created or renamed: null for none, "new" for a new one. */
type Editing = Profile | "new" | null;

export function ProfilesTab({ address, go }: { address: RoutingAddress; go: Go }) {
  const profiles = useRoutingProfiles();
  const names = useRoutingNames(profiles.data);
  const [editing, setEditing] = useState<Editing>(null);
  const [removing, setRemoving] = useState<Profile | null>(null);
  const remove = useRoutingMutation((p: Profile) => routingActions.removeProfile(p.id));
  return (
    <>
      <QueryBoundary query={profiles} pending={<Skeleton style={{ height: 320, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
        {(list) => {
          if (list.length === 0) {
            return (
              <section className="card glass">
                <EmptyState icon={ListOrdered} title={t("serverRouting.profiles.emptyTitle")} text={t("serverRouting.profiles.emptyText")}>
                  <Button variant="primary" onClick={() => setEditing("new")}>
                    <Plus size={18} aria-hidden /> {t("serverRouting.profiles.add")}
                  </Button>
                </EmptyState>
              </section>
            );
          }
          const current = list.find((p) => p.id === address.profile) ?? list[0]!;
          return (
            <div className="rt-split">
              <ProfileList list={list} current={current.id} onPick={(id) => go({ profile: id })} onAdd={() => setEditing("new")} />
              {/* Keyed by the profile: another one starts with its own list and no form open. */}
              <ProfilePanel key={current.id} profile={current} names={names} address={address} go={go} onEdit={() => setEditing(current)} onRemove={() => setRemoving(current)} />
            </div>
          );
        }}
      </QueryBoundary>
      <ProfileDrawer editing={editing} onClose={() => setEditing(null)} onCreated={(p) => go({ profile: p.id })} />
      <RemoveConfirm item={removing} title={(p) => t("serverRouting.profiles.deleteTitle", { name: p.name })} text={t("serverRouting.profiles.deleteText")} remove={remove} onClose={() => setRemoving(null)} onRemoved={() => go({})} />
    </>
  );
}

function ProfileList({ list, current, onPick, onAdd }: { list: Profile[]; current: number; onPick: (id: number) => void; onAdd: () => void }) {
  return (
    <nav className="card glass rt-list" aria-label={t("serverRouting.profiles.list")}>
      <ul className="flex flex-col gap-1">
        {list.map((p) => {
          const on = p.nodes.filter((n) => n.enabled).length;
          return (
            <li key={p.id}>
              <button type="button" className="rt-list-item" aria-current={p.id === current ? "true" : undefined} onClick={() => onPick(p.id)}>
                <span className="rt-list-name">{p.name}</span>
                <span className="rt-list-sub">
                  {t("serverRouting.profiles.rules", { n: p.rules.length })} · {on ? t("serverRouting.profiles.onNodes", { n: on }) : t("serverRouting.profiles.unassigned")}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
      <Button size="sm" variant="ghost" className="mt-2 self-start" onClick={onAdd}>
        <Plus size={16} aria-hidden /> {t("serverRouting.profiles.add")}
      </Button>
    </nav>
  );
}

/** The nodes the profile runs on, by name, the switched-off ones marked; the way to «Назначение на ноды». */
function AssignedLine({ profile, names, onNodes }: { profile: Profile; names: Names; onNodes: () => void }) {
  const list = profile.nodes.map((n) => (n.enabled ? nodeName(names.nodes, n.node_id) : t("serverRouting.profiles.nodeOff", { name: nodeName(names.nodes, n.node_id) })));
  return (
    <p className="mb-3 flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-[var(--ink-600)]">
      <Server size={14} className="shrink-0" aria-hidden />
      <span>{list.length ? t("serverRouting.profiles.nodes", { list: list.join(", ") }) : t("serverRouting.profiles.noNodes")}</span>
      <button type="button" className="link-btn" onClick={onNodes}>
        {t("serverRouting.profiles.assign")}
      </button>
    </p>
  );
}

function ProfilePanel({ profile, names, address, go, onEdit, onRemove }: { profile: Profile; names: Names; address: RoutingAddress; go: Go; onEdit: () => void; onRemove: () => void }) {
  // A rule being added: a new one, or a copy of one ({ copy }); null while none is.
  const [adding, setAdding] = useState<{ copy?: Rule } | null>(null);
  // A rule named in the address opens its form: the topology's and the route test's way in.
  const opened = address.rule === undefined ? undefined : profile.rules.find((r) => r.id === address.rule);
  const actions = (
    <div className="flex items-center gap-1">
      <Button size="sm" variant="primary" onClick={() => setAdding({})}>
        <Plus size={16} aria-hidden /> {t("serverRouting.rules.add")}
      </Button>
      <button type="button" className="icon-btn" aria-label={t("serverRouting.profiles.edit", { name: profile.name })} title={t("serverRouting.profiles.edit", { name: profile.name })} onClick={onEdit}>
        <Pencil size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" aria-label={t("serverRouting.profiles.delete", { name: profile.name })} title={t("serverRouting.profiles.delete", { name: profile.name })} onClick={onRemove}>
        <Trash2 size={16} aria-hidden />
      </button>
    </div>
  );
  return (
    <section className="card glass min-w-0">
      <CardHead title={profile.name} sub={profile.description || undefined} aside={actions} />
      <AssignedLine profile={profile} names={names} onNodes={() => go({ rtab: "nodes" })} />
      <RuleList profile={profile} names={names} onEdit={(r) => go({ profile: profile.id, rule: r.id })} onCopy={(r) => setAdding({ copy: r })} />
      <RuleDrawer
        profile={profile}
        rule={opened}
        copy={adding?.copy}
        open={adding !== null || opened !== undefined}
        onClose={() => {
          setAdding(null);
          if (opened) go({ profile: profile.id });
        }}
        onAdded={(r) => {
          // A copy sent to another profile: that profile is shown, with the copy last.
          if (r.profile_id !== profile.id) go({ profile: r.profile_id });
        }}
      />
    </section>
  );
}

/** A profile created or renamed: a new one is shown at once; the refusals stand under their fields. */
function useSaveProfile(editing: Editing, done: (p: Profile) => void, setErrors: (e: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (body: Schemas["RoutingProfileInput"]) => (editing && editing !== "new" ? routingActions.updateProfile({ id: editing.id, body }) : routingActions.createProfile(body)),
    onSuccess: (p) => {
      toast.ok(t("serverRouting.profiles.saved", { name: p.name }));
      done(p);
    },
    onError: (e) => onFormError(e, toast, setErrors),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

/** A new profile's name and description, or a profile's new ones. */
function ProfileDrawer({ editing, onClose, onCreated }: { editing: Editing; onClose: () => void; onCreated: (p: Profile) => void }) {
  const id = useId();
  const { form, setForm, errors, setErrors } = useDrawerForm(openedOf(editing), () => (editing && editing !== "new" ? { name: editing.name, description: editing.description } : { name: "", description: "" }));
  const save = useSaveProfile(
    editing,
    (p) => {
      if (editing === "new") onCreated(p);
      onClose();
    },
    setErrors,
  );
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (form.name.trim()) save.mutate({ name: form.name.trim(), description: form.description.trim() || undefined });
  };
  return (
    <Drawer
      open={editing !== null}
      onOpenChange={(v) => !v && onClose()}
      title={editing === "new" ? t("serverRouting.profiles.newTitle") : t("serverRouting.profiles.editTitle")}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending} disabled={!form.name.trim()}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} className="pt-5" noValidate>
        <Field label={t("serverRouting.profiles.name")} htmlFor={`${id}-name`} hint={t("serverRouting.profiles.nameHint")} error={errors.name}>
          <input id={`${id}-name`} className="input" value={form.name} maxLength={64} autoComplete="off" onChange={(e) => setForm({ ...form, name: e.target.value })} aria-invalid={!!errors.name} />
        </Field>
        <Field label={t("serverRouting.profiles.description")} htmlFor={`${id}-desc`} error={errors.description}>
          <textarea id={`${id}-desc`} className="input min-h-[72px] py-2" value={form.description} maxLength={500} onChange={(e) => setForm({ ...form, description: e.target.value })} aria-invalid={!!errors.description} />
        </Field>
      </form>
    </Drawer>
  );
}
