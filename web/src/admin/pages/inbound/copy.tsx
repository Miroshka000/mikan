import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk, useLocalNode, useNodes } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { useToast } from "../../../components/toast";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { formErrors, looseErrors, onFormError } from "../../../lib/fields";
import { copyTargets } from "../../../lib/local-node";
import { nodeLabel } from "../../../lib/node-label";
import { useOpening } from "../../../lib/opening";
import { copyErrorPaths, copyPlan } from "./copy-model";
import { RealitySite } from "./reality-site";
import { Select } from "../../../components/select";

type Node = Schemas["NodeInfo"];

/** A copy: the protocol copied, what the copy changes, and the opening of the drawer it was made in. */
type CopyVars = { id: number; body: Schemas["CopyInboundInputBody"]; at: number };

/**
 * The copy, and what each end of it does: the protocols refresh on a copy made, and the drawer
 * closes; a refusal goes under the form's fields. The drawer closes or fills only while the
 * opening it was made in lasts (useOpening).
 */
function useCopy(opening: { readonly current: number }, onClose: () => void, setErrors: (errors: Record<string, string>) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ id, body }: CopyVars) => unwrap(api.POST("/api/v1/inbounds/{id}/copy", { params: { path: { id } }, body })),
    onSuccess: (v, { at }) => {
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      toast.ok(t("inbounds.copy.done", { name: v.sub_name, port: v.port }));
      if (at === opening.current) onClose();
    },
    onError: (e, { at }) => {
      if (at === opening.current) onFormError(e, toast, (fields) => setErrors(formErrors(fields)));
      else toast.error(errorText(e));
    },
  });
}

/**
 * Copies a set-up protocol to the same or another node: the same settings with keys of its
 * own; only the port and, for REALITY, the masking site may change.
 */
export function CopyDrawer({ inbound, onClose }: { inbound: Inbound | null; onClose: () => void }) {
  const c = useCopyForm(inbound, onClose);
  const { chosen, errors, setErrors } = c;
  return (
    <Drawer
      open={!!inbound}
      onOpenChange={(v) => !v && onClose()}
      title={t("inbounds.copy.title", { name: inbound?.sub_name ?? "" })}
      meta={inbound ? `${inbound.title} · ${inbound.name}` : undefined}
      footer={
        <DrawerFooter form="copy-inbound" onCancel={onClose} loading={c.copy.isPending && c.copy.variables?.id === inbound?.id}>
          {t("inbounds.copy.submit")}
        </DrawerFooter>
      }
    >
      <form id="copy-inbound" onSubmit={c.submit} className="pt-5" noValidate>
        <Refusals list={looseErrors(errors, copyErrorPaths({ others: c.others, reality: c.reality, dest: c.dest }))} />
        <p className="banner info mb-4" role="note">
          {t("inbounds.copy.lead")}
        </p>
        {c.others ? <NodeField targets={c.targets} value={chosen} error={errors.node_id} onChange={c.setNodeId} /> : null}
        <PortField
          inbound={inbound}
          value={c.port}
          error={errors.port}
          onChange={(v) => {
            c.setPort(v);
            setErrors(({ port: _, ...rest }) => rest);
          }}
        />
        {c.reality && inbound ? (
          <RealitySite
            id="cp"
            nodeId={chosen}
            dest={c.dest}
            sni={c.sni}
            errors={errors}
            setErrors={setErrors}
            destHint={t("inbounds.copy.destHint")}
            onChange={(d, s) => {
              c.setDest(d);
              c.setSni(s);
            }}
          />
        ) : null}
        <p className="text-xs text-[var(--ink-500)]">{c.sameNode ? t("inbounds.copy.noteSame") : t("inbounds.copy.noteOther")}</p>
      </form>
    </Drawer>
  );
}

/** The copy's form: the node, the port and the REALITY site, filled anew at each opening, the refusals under them, and the copy. */
function useCopyForm(inbound: Inbound | null, onClose: () => void) {
  const nodes = useNodes();
  const localNode = useLocalNode();
  const [nodeId, setNodeId] = useState(0);
  const [port, setPort] = useState("");
  const [dest, setDest] = useState("");
  const [sni, setSni] = useState("");
  const [errors, setErrors] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!inbound) return;
    setNodeId(inbound.node_id);
    setPort("");
    setDest(inbound.dest ?? "");
    setSni(inbound.server_names?.[0] ?? "");
    setErrors({});
  }, [inbound]);
  // A slow copy closes, or fills with its refusal, only the opening it was made in.
  const opening = useOpening(inbound);
  const copy = useCopy(opening, onClose, setErrors);
  const reality = inbound?.dest !== undefined;
  // An own node a panel that runs alone does not run takes no copy (copyTargets).
  const { targets, chosen } = copyTargets(nodes.data ?? [], localNode, nodeId);
  const sameNode = chosen === inbound?.node_id;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!inbound) return;
    const plan = copyPlan(inbound, { node: chosen, port, dest, sni });
    if ("errors" in plan) {
      setErrors(plan.errors);
      return;
    }
    copy.mutate({ id: inbound.id, body: plan.body, at: opening.current });
  };
  const others = targets.length > 1 || !sameNode;
  return { setNodeId, port, setPort, dest, setDest, sni, setSni, errors, setErrors, copy, reality, targets, chosen, sameNode, submit, others };
}

/** The node the copy goes to, of the nodes that run; one turned off is listed but cannot be picked. */
function NodeField({ targets, value, error, onChange }: { targets: readonly Node[]; value: number; error?: string; onChange: (id: number) => void }) {
  return (
    <Field label={t("inbounds.copy.node")} htmlFor="cp-node" error={error}>
      <Select id="cp-node" className="input max-w-[320px]" value={value} onChange={(e) => onChange(Number(e.target.value))}>
        {targets.map((n) => (
          <option key={n.id} value={n.id} disabled={!n.enabled}>
            {nodeLabel(n)}
            {n.enabled ? "" : ` — ${t("nodes.disabled")}`}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** The copy's port; left empty, the copy takes the original's, or the first free one when that is taken. */
function PortField({ inbound, value, error, onChange }: { inbound: Inbound | null; value: string; error?: string; onChange: (v: string) => void }) {
  return (
    <Field label={t("inbounds.portLabel")} htmlFor="cp-port" hint={t("inbounds.copy.portHint", { port: inbound?.port ?? "" })} error={error}>
      <input
        id="cp-port"
        className="input max-w-[200px]"
        inputMode="numeric"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={inbound?.port}
        aria-invalid={!!error}
      />
    </Field>
  );
}
