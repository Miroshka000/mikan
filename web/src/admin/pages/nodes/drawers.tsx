// Adding a node, its key and the command to join it, and the form of a node's settings in tabs.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Copy, KeyRound } from "lucide-react";
import { useEffect, useState, type Dispatch, type FormEvent, type SetStateAction } from "react";
import { api, errorText, unwrap, type NodeMode, type Schemas } from "../../../api/client";
import { qk, useNodes, useSettings } from "../../../api/hooks";
import { NO_PEM, type PemPair } from "../../../components/cert-drawer";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Tabs } from "../../../components/tabs";
import { useToast } from "../../../components/toast";
import { Button, Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { useCopy } from "../../../lib/copy";
import { formErrors, looseErrors, onFormError } from "../../../lib/fields";
import { nodeLabel } from "../../../lib/node-label";
import { useOpening } from "../../../lib/opening";
import { changedFields } from "../custom-fields";
import { JoinProgress, type FixActions } from "../node-check";
import { balanceKey } from "../nodes-balance";
import { CertTab } from "./cert-tab";
import { BalanceTab } from "./edit-balance";
import { MainTab } from "./edit-main";
import { errorTabs, MODE_OPTIONS, NODE_FIELDS, NODE_TABS, nodeForm, nodeSave, tabForErrors, withoutErrors, type NodeForm, type NodeSave, type NodeTab, type TabProps } from "./edit-model";
import { NetworkTab } from "./edit-network";

type Node = Schemas["NodeInfo"];

export type Joined = { id: number; name: string; key: string; command: string };

const NEW_NODE = { name: "", host: "", domain: "", api_port: "" };

export function AddNodeDrawer({ open, onOpenChange, onJoined }: { open: boolean; onOpenChange: (v: boolean) => void; onJoined: (j: Joined) => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const settings = useSettings();
  const [form, setForm] = useState(NEW_NODE);
  // null: the panel's default, which may arrive after the drawer opened; a pick is the admin's.
  const [picked, setPicked] = useState<NodeMode | null>(null);
  const mode = picked ?? settings.data?.default_node_mode ?? "auto";
  const [errors, setErrors] = useState<Record<string, string>>({});
  useEffect(() => {
    if (open) {
      setForm(NEW_NODE);
      setPicked(null);
      setErrors({});
    }
  }, [open]);
  const create = useMutation({
    mutationFn: (body: Schemas["CreateNodeInputBody"]) => unwrap(api.POST("/api/v1/nodes", { body })),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      onJoined({ id: r.node.id, name: nodeLabel(r.node), key: r.key, command: r.command });
    },
    onError: (e) => {
      onFormError(e, toast, setErrors);
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const port = form.api_port.trim();
    if (port && !/^\d{1,5}$/.test(port)) {
      setErrors({ api_port: t("errors.api.bad_port") });
      return;
    }
    create.mutate({ name: form.name.trim(), host: form.host.trim(), domain: form.domain.trim() || undefined, api_port: port ? Number(port) : undefined, mode });
  };
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => {
    setForm((f) => ({ ...f, [k]: e.target.value }));
    setErrors(({ [k]: _, ...rest }) => rest);
  };
  return (
    <Drawer
      open={open}
      onOpenChange={onOpenChange}
      title={t("nodes.newTitle")}
      meta={t("nodes.newMeta")}
      footer={
        <DrawerFooter form="add-node" onCancel={() => onOpenChange(false)} loading={create.isPending}>
          {t("nodes.addSubmit")}
        </DrawerFooter>
      }
    >
      <form id="add-node" onSubmit={submit} className="pt-5" noValidate>
        <Field label={t("nodes.name")} htmlFor="n-name" hint={t("nodes.nameHint")} error={errors.name}>
          <input id="n-name" className="input" value={form.name} onChange={set("name")} placeholder={t("nodes.namePlaceholderNew")} maxLength={48} autoComplete="off" aria-invalid={!!errors.name} />
        </Field>
        <Field label={t("nodes.host")} htmlFor="n-host" hint={t("nodes.hostHint")} error={errors.host}>
          <input id="n-host" className="input mono" value={form.host} onChange={set("host")} placeholder="203.0.113.10" autoComplete="off" aria-invalid={!!errors.host} />
        </Field>
        <Field label={t("nodes.domain")} htmlFor="n-domain" hint={t("nodes.domainHint")} error={errors.domain}>
          <input id="n-domain" className="input mono" value={form.domain} onChange={set("domain")} placeholder="us.example.com" autoComplete="off" aria-invalid={!!errors.domain} />
        </Field>
        <Field label={t("nodes.apiPort")} htmlFor="n-port" hint={t("nodes.apiPortHint")} error={errors.api_port}>
          <input id="n-port" className="input max-w-[160px]" inputMode="numeric" value={form.api_port} onChange={set("api_port")} placeholder={t("nodes.apiPortAuto")} aria-invalid={!!errors.api_port} />
        </Field>
        <Field label={t("nodes.modeLabel")} hint={t(`nodes.modeHint.${mode}`)}>
          <Segmented<NodeMode>
            label={t("nodes.modeLabel")}
            value={mode}
            onChange={setPicked}
            options={MODE_OPTIONS.map((o) => ({ value: o.value, label: t(o.labelKey) }))}
          />
        </Field>
      </form>
    </Drawer>
  );
}

/** A value to copy: the command or the key, each on its own, so the key never goes in a shell's history. */
function CopyValue({ value, label, done }: { value: string; label: string; done: string }) {
  const copyText = useCopy();
  return (
    <div className="link-field mt-2">
      <span className="mono break-all text-xs">{value}</span>
      <button type="button" className="icon-btn" onClick={() => void copyText(value, done)} aria-label={label}>
        <Copy size={18} aria-hidden />
      </button>
    </div>
  );
}

/**
 * The join key is shown once: the panel keeps only its fingerprint. The command holds no key:
 * the installer asks for it, so the key stays out of the shell's history and the process list.
 */
export function KeyDrawer({ joined, onClose, actions }: { joined: Joined | null; onClose: () => void; actions: FixActions }) {
  return (
    <Drawer
      open={!!joined}
      onOpenChange={(v) => !v && onClose()}
      title={t("nodes.keyTitle")}
      meta={joined?.name}
      footer={
        <Button variant="primary" onClick={onClose}>
          {t("nodes.keyDone")}
        </Button>
      }
    >
      <div className="pt-5">
        <div className="banner warn mb-4">
          <KeyRound size={18} className="shrink-0" aria-hidden />
          <span>{t("nodes.keyOnce")}</span>
        </div>
        {joined ? (
          <>
            <ol className="mb-4 list-decimal space-y-4 pl-5 text-[13px]">
              <li>
                {t("nodes.keyStep1")}
                <CopyValue value={joined.command} label={t("nodes.copyCommand")} done={t("nodes.commandCopied")} />
              </li>
              <li>
                {t("nodes.keyStep2")}
                <CopyValue value={joined.key} label={t("nodes.copyKey")} done={t("nodes.keyCopied")} />
              </li>
              <li>{t("nodes.keyStep3")}</li>
            </ol>
            <JoinProgress id={joined.id} actions={actions} />
          </>
        ) : null}
      </div>
    </Drawer>
  );
}

/** The tabs of a node's settings; a caller may open the drawer on one of them. */
export type { NodeTab } from "./edit-model";

/** The state of the form while a node is open in it. */
function useNodeEditor(node: Node | null, tab: NodeTab | undefined) {
  const [start, setStart] = useState<Node | null>(null);
  const [form, setForm] = useState<NodeForm | null>(null);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [shown, setShown] = useState<NodeTab>("main");
  const [pem, setPem] = useState<PemPair>(NO_PEM);
  // A node opening (or another one) fills the form and shows the tab asked for; a refresh of
  // the node open leaves the edits alone. Any change drops the own certificate being put in:
  // its private key does not stay in state once the drawer shuts.
  if ((node?.id ?? null) !== (start?.id ?? null)) {
    setStart(node);
    setPem(NO_PEM);
    setErrors({});
    if (node) {
      setForm(nodeForm(node));
      setShown(tab ?? "main");
    }
  }
  const edit: TabProps["edit"] = (patch, ...clear) => {
    setForm((f) => (f ? { ...f, ...(typeof patch === "function" ? patch(f) : patch) } : f));
    if (clear.length > 0) setErrors((e) => withoutErrors(e, clear));
  };
  // Errors on a tab out of sight bring it up; every tab with one gets its mark.
  const showErrors = (next: Record<string, string>) => {
    setErrors(next);
    setShown((cur) => tabForErrors(next, cur));
  };
  return { start, form, errors, shown, setShown, pem, setPem, edit, showErrors };
}

/** A save: the node, what changed and the opening of the drawer it was made in (useOpening). */
type SaveVars = NodeSave & { id: number; at: number };

function useSaveNode(opening: { readonly current: number }, onClose: () => void, showErrors: (errors: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: async ({ id, body, balance }: SaveVars) => {
      const n = await unwrap(api.PATCH("/api/v1/nodes/{id}", { params: { path: { id } }, body }));
      return balance ? unwrap(api.PUT("/api/v1/nodes/{id}/balance", { params: { path: { id } }, body: balance })) : n;
    },
    onSuccess: (_, v) => {
      toast.ok(t("nodes.saved"));
      // A save the admin left behind (the drawer shut, or open on another node) closes nothing.
      if (v.at === opening.current) onClose();
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: balanceKey });
    },
    onError: (e, v) => {
      if (v.at === opening.current) onFormError(e, toast, (fields) => showErrors(formErrors(fields)));
      else toast.error(errorText(e));
    },
  });
}

/**
 * A node's settings in four tabs with one Save for them all: the node's PATCH, and the PUT of its
 * balance when that changed. The form keeps every tab's edits; the tabs read the node's states as
 * the panel reports them now. tab: the one to open on, each time a node opens.
 */
export function EditNodeDrawer({ node, onClose, tab }: { node: Node | null; onClose: () => void; tab?: NodeTab }) {
  const editor = useNodeEditor(node, tab);
  const { start, form } = editor;
  const live = useNodes().data?.find((n) => n.id === node?.id) ?? node;
  // A save answers only the opening it was made in: another node opened since, or none.
  const opening = useOpening(node?.id ?? null);
  const save = useSaveNode(opening, onClose, editor.showErrors);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!start || !form) return;
    const made = nodeSave(start, form, changedFields(form.custom, start.custom_fields));
    if ("errors" in made) {
      editor.showErrors(made.errors);
      return;
    }
    editor.showErrors({});
    save.mutate({ ...made, id: start.id, at: opening.current });
  };
  return (
    <Drawer
      open={!!node}
      onOpenChange={(v) => !v && onClose()}
      title={live ? nodeLabel(live) : ""}
      meta={live?.local ? t("nodes.kindLocal") : t("nodes.kindRemote")}
      // Wider than a form: four tabs, and the table of the shared 443's routes.
      wide
      footer={
        <DrawerFooter form="edit-node" onCancel={onClose} loading={save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      {start && form && live ? <EditForm editor={editor} start={start} form={form} node={live} onSubmit={submit} /> : null}
    </Drawer>
  );
}

function EditForm({ editor, start, form, node, onSubmit }: { editor: ReturnType<typeof useNodeEditor>; start: Node; form: NodeForm; node: Node; onSubmit: (e: FormEvent) => void }) {
  const { errors, shown } = editor;
  const marked = errorTabs(errors);
  return (
    <form id="edit-node" onSubmit={onSubmit} className="pt-5" noValidate>
      <Refusals list={looseErrors(errors, NODE_FIELDS)} />
      <Tabs
        id="node-edit"
        label={t("nodes.edit.tabs.label")}
        value={shown}
        onChange={editor.setShown}
        tabs={NODE_TABS.map((id) => ({ id, label: t(`nodes.edit.tabs.${id}`), alert: marked.includes(id) ? t("nodes.edit.tabErrors") : undefined }))}
      >
        {/* A block of its own: the fields keep their own spacing, not the panel's gap. The
            first section starts right under the title, with no rule between them. */}
        <div>
          <h3 className="card-title mb-4">{t(`nodes.edit.titles.${shown}`)}</h3>
          <div className="[&>.dr-sec:first-child]:border-t-0 [&>.dr-sec:first-child]:pt-0">
            <TabPanel tab={shown} form={form} edit={editor.edit} errors={errors} start={start} node={node} pem={editor.pem} onPem={editor.setPem} />
          </div>
        </div>
      </Tabs>
    </form>
  );
}

function TabPanel({ tab, pem, onPem, ...p }: TabProps & { tab: NodeTab; pem: PemPair; onPem: Dispatch<SetStateAction<PemPair>> }) {
  switch (tab) {
    case "main":
      return <MainTab {...p} />;
    case "network":
      return <NetworkTab {...p} />;
    case "cert":
      return <CertTab {...p} pem={pem} onPem={onPem} />;
    case "balance":
      return <BalanceTab {...p} />;
  }
}
