// «Внешние прокси»: proxies outside the panel's nodes (EXT-<id>) that rules and groups send
// traffic through: SOCKS5, HTTP, VLESS, Shadowsocks. Their secrets never come back from the
// server; a proxy is checked from a node the admin picks: the address sites see through it
// and how long the request took.
import { useMutation } from "@tanstack/react-query";
import { Globe2, Pencil, Plus, Radar, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { errorText, type Schemas } from "../../../api/client";
import { routingActions, useNodes, useRoutingMutation, useRoutingOutbounds } from "../../../api/hooks";
import { QueryBoundary } from "../../../components/query";
import { Select } from "../../../components/select";
import { Switch } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, EmptyState, Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { ipVersionOf, outboundBody, outboundForm, type ExtType, type Outbound } from "./model";
import { OutboundDrawer } from "./outbound-drawer";
import { RemoveConfirm } from "./parts";
import { extAddress, extProbeReason } from "./text";

type Node = Schemas["NodeInfo"];
type Probe = Schemas["ProbeView"];

export function OutboundsTab() {
  const outbounds = useRoutingOutbounds();
  const nodes = useNodes();
  const [editing, setEditing] = useState<Outbound | "new" | null>(null);
  const [removing, setRemoving] = useState<Outbound | null>(null);
  const remove = useRoutingMutation((o: Outbound) => routingActions.removeOutbound(o.id));
  return (
    <section className="card glass">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-[720px] text-[13px] text-[var(--ink-600)]">{t("serverRouting.outbounds.intro")}</p>
        <Button size="sm" variant="primary" onClick={() => setEditing("new")}>
          <Plus size={16} aria-hidden /> {t("serverRouting.outbounds.add")}
        </Button>
      </div>
      <QueryBoundary query={outbounds} pending={<Skeleton style={{ height: 120 }} />}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState icon={Globe2} title={t("serverRouting.outbounds.emptyTitle")} text={t("serverRouting.outbounds.emptyText")} />
          ) : (
            <ul className="row-list" aria-label={t("serverRouting.tabs.outbounds")}>
              {list.map((o) => (
                <li key={o.id} className="py-3">
                  <OutboundRow outbound={o} nodes={nodes.data ?? []} onEdit={() => setEditing(o)} onRemove={() => setRemoving(o)} />
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <OutboundDrawer editing={editing} onClose={() => setEditing(null)} />
      <RemoveConfirm item={removing} title={(o) => t("serverRouting.outbounds.deleteTitle", { name: o.name })} text={t("serverRouting.outbounds.deleteText")} remove={remove} onClose={() => setRemoving(null)} />
    </section>
  );
}

/** «socks5 · proxy.example.com:1080 · только IPv4 · пароль сохранён». */
function facts(o: Outbound): string {
  const parts = [`${t(`serverRouting.outbounds.type.${o.type}`)} · ${extAddress(o)}`];
  const v = ipVersionOf(o.ip_version);
  if (v) parts.push(t(`topology.egress.${v}`));
  if (o.has_secret) parts.push(t(o.type === "vless" ? "serverRouting.outbounds.uuidSaved" : "serverRouting.outbounds.secretSaved"));
  return parts.join(" · ");
}

function OutboundRow({ outbound: o, nodes, onEdit, onRemove }: { outbound: Outbound; nodes: readonly Node[]; onEdit: () => void; onRemove: () => void }) {
  const toast = useToast();
  // The whole proxy goes as it is, its secret kept by the empty field.
  const switching = useRoutingMutation((enabled: boolean) => routingActions.updateOutbound({ id: o.id, body: { ...outboundBody(outboundForm(o)), enabled } }));
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex min-w-0 flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="truncate text-[14px] font-semibold">{o.name}</span>
            <span className="mono text-xs text-[var(--ink-500)]">EXT-{o.id}</span>
            {o.enabled ? null : <Pill tone="off">{t("serverRouting.outbounds.off")}</Pill>}
          </div>
          <p className="mono mt-1 truncate text-xs text-[var(--ink-600)]">{facts(o)}</p>
          {o.note ? <p className="mt-1 text-xs text-[var(--ink-500)]">{o.note}</p> : null}
        </div>
        <Switch checked={o.enabled} disabled={switching.isPending} label={t("serverRouting.outbounds.enabled", { name: o.name })} onChange={(v) => switching.mutate(v, { onError: (e) => toast.error(errorText(e)) })} />
        <button type="button" className="icon-btn" aria-label={t("serverRouting.outbounds.edit", { name: o.name })} title={t("serverRouting.outbounds.edit", { name: o.name })} onClick={onEdit}>
          <Pencil size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("serverRouting.outbounds.delete", { name: o.name })} title={t("serverRouting.outbounds.delete", { name: o.name })} onClick={onRemove}>
          <Trash2 size={16} aria-hidden />
        </button>
      </div>
      {/* A result is of the settings it was checked with: a save, which moves the time of the last change, drops it. */}
      <ProbeFromNode key={o.updated_at} outbound={o} nodes={nodes} />
    </div>
  );
}

/** What a probe through the proxy saw: the address sites see, the data centre and how long it took, or why nothing got out and what to look at. */
function ProbeResult({ p, type }: { p: Probe; type: ExtType }) {
  if (!p.ok)
    return (
      <span className="flex flex-wrap items-center gap-2 text-xs text-[var(--ink-600)]">
        <Pill tone="bad">{t("cascade.down")}</Pill>
        {extProbeReason(type, p.error)}
      </span>
    );
  const extra = [p.colo ? t("cascade.colo", { colo: p.colo }) : "", p.latency_ms ? t("serverRouting.outbounds.latency", { ms: p.latency_ms }) : ""].filter(Boolean).join(" · ");
  return (
    <span className="flex flex-wrap items-center gap-2 text-xs text-[var(--ink-500)]">
      <Pill tone="ok">{t("cascade.exitIP", { ip: p.ip ?? "" })}</Pill>
      {extra}
    </span>
  );
}

/** «Проверить с ноды X»: the proxy is dialled from the node picked, whether its rules use it or not. */
function ProbeFromNode({ outbound, nodes }: { outbound: Outbound; nodes: readonly Node[] }) {
  const id = useId();
  const usable = nodes.filter((n) => n.enabled);
  const [picked, setPicked] = useState<number | null>(null);
  const node = picked ?? usable[0]?.id;
  const probe = useMutation({ mutationFn: (n: number) => routingActions.probe({ node: n, target: `EXT-${outbound.id}` }) });
  if (usable.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-2">
      <label htmlFor={id} className="text-xs text-[var(--ink-500)]">
        {t("serverRouting.outbounds.probeFrom")}
      </label>
      <Select id={id} className="input h-8 w-[200px] text-[13px]" value={String(node)} onChange={(e) => setPicked(Number(e.target.value))}>
        {usable.map((n) => (
          <option key={n.id} value={String(n.id)}>
            {nodeLabel(n)}
          </option>
        ))}
      </Select>
      <Button size="sm" loading={probe.isPending} disabled={node === undefined} onClick={() => node !== undefined && probe.mutate(node)}>
        {probe.isPending ? null : <Radar size={16} aria-hidden />} {t("serverRouting.outbounds.probe")}
      </Button>
      <span role="status" className="min-w-0">
        {probe.data && probe.variables === node ? <ProbeResult p={probe.data} type={outbound.type} /> : null}
        {probe.error ? <Pill tone="bad">{errorText(probe.error)}</Pill> : null}
      </span>
    </div>
  );
}
