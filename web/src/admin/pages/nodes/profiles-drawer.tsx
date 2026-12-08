import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Layers, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { api, apiCodeText, errorText, unwrap, type NodeProfile, type ProfileItem, type Schemas } from "../../../api/client";
import { qk, useInboundSchema, useNodeProfiles, useNodes, usePresets } from "../../../api/hooks";
import { Confirm, Drawer } from "../../../components/overlay";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, EmptyState, ErrorState, Field, Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { SchemaForm } from "../inbound/schema-form";
import { defaultFieldsForSchema, normalizeFieldsForSubmit, type FieldValues } from "../inbound/schema-model";

type Outcome = Schemas["NodeApplyOutcome"];

type ViewState =
  | { mode: "list" }
  | { mode: "edit"; profile?: NodeProfile }
  | { mode: "apply"; profile: NodeProfile };

export function NodeProfilesDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [view, setView] = useState<ViewState>({ mode: "list" });
  const profiles = useNodeProfiles();
  const qc = useQueryClient();
  const toast = useToast();
  const [removing, setRemoving] = useState<NodeProfile | null>(null);

  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/node-profiles/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.nodeProfiles });
      toast.ok(t("nodes.profiles.deleted"));
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const handleClose = () => {
    setView({ mode: "list" });
    onClose();
  };

  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && handleClose()}
      title={t("nodes.profiles.title")}
      meta={t("nodes.profiles.sub")}
      footer={
        view.mode === "list" ? (
          <div className="flex justify-end gap-2">
            <Button onClick={handleClose}>{t("common.close")}</Button>
            <Button variant="primary" onClick={() => setView({ mode: "edit" })}>
              <Plus size={16} aria-hidden /> {t("nodes.profiles.new")}
            </Button>
          </div>
        ) : undefined
      }
    >
      {view.mode === "list" ? (
        <div className="space-y-3">
          {profiles.isError ? (
            <ErrorState text={errorText(profiles.error)} onRetry={profiles.isFetching ? undefined : () => void profiles.refetch()} />
          ) : !profiles.data ? (
            <Skeleton style={{ display: "block", height: 96, borderRadius: 16 }} />
          ) : profiles.data.length === 0 ? (
            <EmptyState title={t("nodes.profiles.emptyTitle")} text={t("nodes.profiles.emptyText")} />
          ) : (
            profiles.data.map((p) => (
              <div key={p.id} className="panel-soft rounded-2xl p-4">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div>
                    <div className="font-semibold text-[var(--ink-900)]">{p.name}</div>
                    {p.description ? <p className="mt-0.5 text-xs text-[var(--ink-500)]">{p.description}</p> : null}
                    <div className="mt-2 flex flex-wrap gap-1.5">
                      {p.items.map((it, idx) => (
                        <Pill key={idx} tone="off">
                          {it.display_name || it.preset || it.type}
                          {it.port ? `:${it.port}` : ""}
                        </Pill>
                      ))}
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <Button size="sm" variant="primary" onClick={() => setView({ mode: "apply", profile: p })}>
                      <Layers size={14} aria-hidden /> {t("nodes.profiles.apply")}
                    </Button>
                    <Button size="sm" onClick={() => setView({ mode: "edit", profile: p })}>
                      {t("nodes.profiles.edit")}
                    </Button>
                    <Button size="sm" variant="ghost" aria-label={t("nodes.profiles.deleteProfile", { name: p.name })} onClick={() => setRemoving(p)}>
                      <Trash2 size={14} aria-hidden />
                    </Button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      ) : view.mode === "edit" ? (
        <ProfileEditor profile={view.profile} onDone={() => setView({ mode: "list" })} />
      ) : (
        <ApplyProfileForm profile={view.profile} onDone={() => setView({ mode: "list" })} />
      )}
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && setRemoving(null)}
        title={t("nodes.profiles.deleteTitle", { name: removing?.name ?? "" })}
        text={t("nodes.profiles.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing.id, { onSuccess: () => setRemoving(null) })}
      />
    </Drawer>
  );
}

type DraftItem = {
  kind: "preset" | "schema";
  preset: string;
  type: string;
  fields: FieldValues;
  port: string;
  displayName: string;
  raw?: ProfileItem;
};

function ProfileEditor({ profile, onDone }: { profile?: NodeProfile; onDone: () => void }) {
  const presets = usePresets();
  const schemas = useInboundSchema();
  const qc = useQueryClient();
  const toast = useToast();

  const [name, setName] = useState(profile?.name ?? "");
  const [description, setDescription] = useState(profile?.description ?? "");
  const [items, setItems] = useState<DraftItem[]>(() => {
    if (profile && profile.items.length > 0) {
      return profile.items.map((it) => ({
        kind: it.type && !it.preset ? "schema" : "preset",
        preset: it.preset ?? "vless_reality_xhttp",
        type: it.type ?? "vless",
        fields: (it.fields ?? {}) as FieldValues,
        port: it.port ?? "",
        displayName: it.display_name ?? "",
        raw: it,
      }));
    }
    return [{ kind: "preset", preset: "vless_reality_xhttp", type: "vless", fields: {}, port: "", displayName: "" }];
  });

  const save = useMutation({
    mutationFn: (payload: { name: string; description: string; items: ProfileItem[] }) =>
      profile
        ? unwrap(api.PATCH("/api/v1/node-profiles/{id}", { params: { path: { id: profile.id } }, body: payload }))
        : unwrap(api.POST("/api/v1/node-profiles", { body: payload })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.nodeProfiles });
      toast.ok(t("nodes.profiles.saved"));
      onDone();
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const updateItem = (idx: number, patch: Partial<DraftItem>) =>
    setItems((prev) => prev.map((it, i) => (i === idx ? { ...it, ...patch } : it)));

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const out: ProfileItem[] = items.map((it) => {
      const base: ProfileItem = { ...(it.raw ?? {}) };
      if (it.port.trim()) base.port = it.port.trim();
      else delete base.port;
      if (it.displayName.trim()) base.display_name = it.displayName.trim();
      else delete base.display_name;
      if (it.kind === "schema") {
        const sch = schemas.data?.find((s) => s.type === it.type);
        delete base.preset;
        delete base.config;
        base.type = it.type;
        base.fields = sch ? normalizeFieldsForSubmit(sch, it.fields) : it.fields;
      } else {
        delete base.type;
        delete base.fields;
        if (it.preset !== "custom") delete base.config;
        base.preset = it.preset;
      }
      return base;
    });
    save.mutate({ name: name.trim(), description: description.trim(), items: out });
  };

  const schemaList = schemas.data ?? [];
  const presetList = (presets.data ?? []).filter((p) => p.id !== "custom");

  return (
    <form onSubmit={submit} className="space-y-4">
      <Field label={t("nodes.profiles.nameLabel")} htmlFor="np-name">
        <input id="np-name" className="input" value={name} onChange={(e) => setName(e.target.value)} required />
      </Field>
      <Field label={t("nodes.profiles.descLabel")} htmlFor="np-desc">
        <input id="np-desc" className="input" value={description} onChange={(e) => setDescription(e.target.value)} />
      </Field>
      <div className="space-y-3">
        <div className="flex items-center justify-between">
          <span className="text-xs font-semibold text-[var(--ink-500)]">{t("nodes.profiles.itemsLabel")}</span>
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              setItems((prev) => [
                ...prev,
                { kind: "preset", preset: presetList[0]?.id ?? "vless_reality_xhttp", type: schemaList[0]?.type ?? "vless", fields: {}, port: "", displayName: "" },
              ])
            }
          >
            <Plus size={14} aria-hidden /> {t("nodes.profiles.addItem")}
          </Button>
        </div>
        {items.map((it, idx) => {
          const sch = schemaList.find((s) => s.type === it.type);
          return (
            <div key={idx} className="panel-soft space-y-3 rounded-2xl p-3">
              <div className="flex items-center justify-between gap-2">
                <Select
                  className="input max-w-[180px]"
                  value={it.kind}
                  onChange={(e) => {
                    const kind = e.target.value as "preset" | "schema";
                    const nextSch = schemaList.find((s) => s.type === it.type);
                    updateItem(idx, {
                      kind,
                      fields: kind === "schema" && nextSch ? defaultFieldsForSchema(nextSch) : it.fields,
                    });
                  }}
                >
                  <option value="preset">{t("inbounds.addKindPreset")}</option>
                  <option value="schema">{t("inbounds.addKindSchema")}</option>
                </Select>
                {items.length > 1 ? (
                  <Button size="sm" variant="ghost" aria-label={t("nodes.profiles.removeItem", { n: idx + 1 })} onClick={() => setItems((prev) => prev.filter((_, i) => i !== idx))}>
                    <Trash2 size={14} aria-hidden />
                  </Button>
                ) : null}
              </div>
              {it.kind === "preset" ? (
                <Field label={t("inbounds.protocol")}>
                  <Select className="input" value={it.preset} onChange={(e) => updateItem(idx, { preset: e.target.value })}>
                    {presetList.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.default_name || p.id} ({p.default_port}/{p.network})
                      </option>
                    ))}
                  </Select>
                </Field>
              ) : (
                <>
                  <Field label={t("inbounds.protocol")}>
                    <Select
                      className="input"
                      value={it.type}
                      onChange={(e) => {
                        const nextType = e.target.value;
                        const nextSch = schemaList.find((s) => s.type === nextType);
                        updateItem(idx, { type: nextType, fields: nextSch ? defaultFieldsForSchema(nextSch) : {} });
                      }}
                    >
                      {schemaList.map((s) => (
                        <option key={s.type} value={s.type}>
                          {s.title} ({s.default_port}/{s.network})
                        </option>
                      ))}
                    </Select>
                  </Field>
                  {sch ? <SchemaForm schema={sch} values={it.fields} onChange={(fields) => updateItem(idx, { fields })} /> : null}
                </>
              )}
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label={t("inbounds.portLabel")}>
                  <input className="input" value={it.port} onChange={(e) => updateItem(idx, { port: e.target.value })} placeholder={t("nodes.profiles.portDefault")} />
                </Field>
                <Field label={t("inbounds.displayName")}>
                  <input className="input" value={it.displayName} onChange={(e) => updateItem(idx, { displayName: e.target.value })} />
                </Field>
              </div>
            </div>
          );
        })}
      </div>
      <div className="flex justify-end gap-2 pt-2">
        <Button onClick={onDone}>{t("common.cancel")}</Button>
        <Button type="submit" variant="primary" loading={save.isPending} disabled={!name.trim() || items.length === 0}>
          {t("common.save")}
        </Button>
      </div>
    </form>
  );
}

/**
 * The profile on the nodes ticked. With the clean-up on, the connections the profile would
 * delete on every node are asked about first; what it did on each node is shown after.
 */
function ApplyProfileForm({ profile, onDone }: { profile: NodeProfile; onDone: () => void }) {
  const nodes = useNodes();
  const qc = useQueryClient();
  const toast = useToast();
  const [selected, setSelected] = useState<number[]>([]);
  const [replace, setReplace] = useState(false);
  const [asking, setAsking] = useState(false);
  const [outcomes, setOutcomes] = useState<Outcome[] | null>(null);

  const toggle = (id: number) =>
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));

  const apply = useMutation({
    mutationFn: (body: Schemas["ApplyNodeProfileInputBody"]) => unwrap(api.POST("/api/v1/node-profiles/{id}/apply", { params: { path: { id: profile.id } }, body })),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      const created = res.results.reduce((acc, r) => acc + r.created, 0);
      if (res.results.some((r) => r.error)) toast.error(t("nodes.profiles.appliedPart"));
      else toast.ok(t("nodes.profiles.applied", { count: created }));
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const run = () =>
    apply.mutate(
      { node_ids: selected, replace },
      {
        onSuccess: (res) => {
          setAsking(false);
          setOutcomes(res.results);
        },
      },
    );

  if (outcomes) return <ApplyOutcomes outcomes={outcomes} names={nodes.data} onDone={onDone} />;
  return (
    <div className="space-y-4">
      <div className="text-sm font-semibold text-[var(--ink-900)]">{profile.name}</div>
      <div className="space-y-2">
        {(nodes.data ?? []).map((n) => (
          <label key={n.id} className="panel-soft flex cursor-pointer items-center justify-between gap-3 rounded-xl px-3 py-2.5">
            <div>
              <div className="text-sm font-medium">{nodeLabel(n)}</div>
              <div className="text-xs text-[var(--ink-500)]">{t(`nodes.mode.${n.mode}`)}</div>
            </div>
            <input type="checkbox" checked={selected.includes(n.id)} onChange={() => toggle(n.id)} />
          </label>
        ))}
      </div>
      <SwitchRow label={t("nodes.profiles.replace")} sub={t("nodes.profiles.replaceHint")} checked={replace} onChange={setReplace} />
      <div className="flex justify-end gap-2 pt-2">
        <Button onClick={onDone}>{t("common.cancel")}</Button>
        <Button variant="primary" loading={apply.isPending} disabled={selected.length === 0} onClick={() => (replace ? setAsking(true) : run())}>
          {t("nodes.profiles.apply")}
        </Button>
      </div>
      <Confirm
        open={asking}
        onOpenChange={setAsking}
        title={t("nodes.profiles.replaceTitle", { n: selected.length })}
        text={t("nodes.profiles.replaceText")}
        confirm={t("nodes.profiles.replaceConfirm")}
        danger
        loading={apply.isPending}
        onConfirm={run}
      />
    </div>
  );
}

/** What the profile did on each node: the connections it created, skipped and removed, or why it did not apply there. */
function ApplyOutcomes({ outcomes, names, onDone }: { outcomes: Outcome[]; names: Schemas["NodeInfo"][] | undefined; onDone: () => void }) {
  const nameOf = (r: Outcome) => {
    const n = names?.find((x) => x.id === r.node_id);
    return n ? nodeLabel(n) : r.node_name || `#${r.node_id}`;
  };
  return (
    <div className="space-y-4">
      <div className="text-sm font-semibold text-[var(--ink-900)]">{t("nodes.profiles.outcomes")}</div>
      <ul className="space-y-2">
        {outcomes.map((r) => (
          <li key={r.node_id} className="panel-soft rounded-xl px-3 py-2.5">
            <div className="text-sm font-medium">{nameOf(r)}</div>
            {r.error ? (
              <p className="text-xs text-[var(--berry-600)]">{apiCodeText(r.error)}</p>
            ) : (
              <p className="text-xs text-[var(--ink-500)]">{t("nodes.profiles.outcome", { created: r.created, skipped: r.skipped, removed: r.removed ?? 0 })}</p>
            )}
          </li>
        ))}
      </ul>
      <div className="flex justify-end pt-2">
        <Button variant="primary" onClick={onDone}>
          {t("nodes.keyDone")}
        </Button>
      </div>
    </div>
  );
}
