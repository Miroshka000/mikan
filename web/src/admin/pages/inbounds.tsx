import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowUpDown, Copy, Pencil, Plus, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../api/client";
import { qk, useInbounds, useNodes } from "../../api/hooks";
import { Confirm } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { useToast } from "../../components/toast";
import { Button, EmptyState, PageHeader, Pill, Segmented, Skeleton } from "../../components/ui";
import { Switch } from "../../components/switch";
import { hasTag, TagChips, TagFilter } from "../../components/tags";
import { t, tMaybe } from "../../i18n";
import { whyLines } from "../../lib/device-reports";
import { ago, maskedAs } from "../../lib/format";
import { hopMemoryMB, hopPorts, MAX_HOP_PORTS } from "../../lib/hop";
import { nodeLabel } from "../../lib/node-label";
import { hostPort, listenerError } from "./inbound/shared";
import { AddDrawer } from "./inbound/add";
import { EditDrawer } from "./inbound/edit";
import { CopyDrawer } from "./inbound/copy";
import { ExitBar } from "./inbound/exit-bar";
import { ServerOrderDrawer } from "./server-order/order-drawer";
import { Select } from "../../components/select";

export function InboundsPage() {
  const all = useInbounds();
  const nodes = useNodes();
  const qc = useQueryClient();
  const toast = useToast();
  const [picked, setNodeId] = useState<number | null>(null);
  // The panel's own node until the admin picks another one (its id is not a constant).
  const nodeId = picked ?? nodes.data?.find((n) => n.local)?.id ?? nodes.data?.[0]?.id ?? 1;
  const multi = (nodes.data?.length ?? 0) > 1;
  const node = nodes.data?.find((n) => n.id === nodeId);
  // One node: its inbounds are all there is; several: the chosen node's.
  const ofNode = useMemo(() => (all.data ?? []).filter((i) => !multi || i.node_id === nodeId), [all.data, multi, nodeId]);
  // One label to show only the node's protocols with it; one they do not have filters nothing.
  const [tag, setTag] = useState("");
  const filter = tag && ofNode.some((i) => hasTag(i.tags, tag)) ? tag : "";
  const inbounds = useMemo(() => (filter ? ofNode.filter((i) => hasTag(i.tags, filter)) : ofNode), [ofNode, filter]);
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Inbound | null>(null);
  const [copying, setCopying] = useState<Inbound | null>(null);
  const [removing, setRemoving] = useState<Inbound | null>(null);
  // «Порядок в подписке»: every server of every node in one list.
  const [ordering, setOrdering] = useState(false);
  // Ticked inbounds of the node on screen, for setting their exit at once.
  const [selected, setSelected] = useState<ReadonlySet<number>>(new Set());
  const chosen = useMemo(() => inbounds.filter((i) => selected.has(i.id)), [inbounds, selected]);
  const toggle = (id: number) =>
    setSelected((s) => {
      const next = new Set(s);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const allTicked = inbounds.length > 0 && chosen.length === inbounds.length;
  const patch = useMutation({
    mutationFn: ({ id, body }: { id: number; body: Schemas["PatchInboundInputBody"] }) => unwrap(api.PATCH("/api/v1/inbounds/{id}", { params: { path: { id } }, body })),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.inbounds }),
    onError: (e) => toast.error(errorText(e)),
  });
  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/inbounds/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      toast.ok(t("inbounds.deleted"));
      setRemoving(null);
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const seedDefaults = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/nodes/{id}/defaults", { params: { path: { id } } })),
    onSuccess: (r) => {
      toast.ok(t("nodes.defaultsAdded", { count: r.created.length }));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
    onError: (e) => toast.error(errorText(e)),
  });

  return (
    <>
      <PageHeader
        title={t("nav.inbounds")}
        sub={t("inbounds.subtitle")}
        actions={
          <>
            {all.data && all.data.length > 0 ? (
              <Button onClick={() => setOrdering(true)} aria-label={t("serverOrder.title")}>
                <ArrowUpDown size={18} aria-hidden />
                <span className="max-[760px]:hidden">{t("serverOrder.title")}</span>
              </Button>
            ) : null}
            <Button variant="primary" onClick={() => setAdding(true)}>
              <Plus size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("common.add")}</span>
            </Button>
          </>
        }
      />
      {multi && nodes.data ? (
        nodes.data.length <= 4 ? (
          <div className="max-w-full overflow-x-auto">
            <Segmented value={String(nodeId)} label={t("inbounds.node")} options={nodes.data.map((n) => ({ value: String(n.id), label: nodeLabel(n) }))} onChange={(v) => {
                setNodeId(Number(v));
                setSelected(new Set());
              }} />
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-3">
            <label htmlFor="inbounds-node" className="text-[13px] font-medium text-[var(--ink-700)]">
              {t("inbounds.node")}
            </label>
            <Select id="inbounds-node" className="input max-w-[320px]" value={nodeId} onChange={(e) => {
                setNodeId(Number(e.target.value));
                setSelected(new Set());
              }}>
              {nodes.data.map((n) => (
                <option key={n.id} value={n.id}>
                  {nodeLabel(n)}
                </option>
              ))}
            </Select>
          </div>
        )
      ) : null}
      <TagFilter
        items={ofNode}
        value={filter}
        onChange={(v) => {
          setTag(v);
          setSelected(new Set());
        }}
      />
      <QueryBoundary
        query={all}
        pending={
          <div className="grid gap-4 lg:grid-cols-2">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} style={{ height: 150, borderRadius: 20 }} />
            ))}
          </div>
        }
        wrap={(state) => <section className="card glass">{state}</section>}
      >
        {() =>
          inbounds.length === 0 ? (
            <section className="card glass">
              <EmptyState title={multi ? t("inbounds.nodeEmptyTitle") : t("inbounds.emptyTitle")} text={node?.mode === "manual" || node?.mode === "expert" ? t("inbounds.manualEmptyText") : multi ? t("inbounds.nodeEmptyText") : t("inbounds.emptyText")}>
                <div className="flex flex-wrap justify-center gap-2">
                  <Button variant="primary" onClick={() => setAdding(true)}>
                    <Plus size={18} aria-hidden /> {t("inbounds.add")}
                  </Button>
                  {node?.mode === "auto" && (node.missing_defaults?.length ?? 0) > 0 ? (
                    <Button loading={seedDefaults.isPending} onClick={() => seedDefaults.mutate(node.id)}>
                      {t("nodes.seedDefaults")}
                    </Button>
                  ) : null}
                </div>
              </EmptyState>
            </section>
          ) : (
            <>
            {inbounds.length > 1 ? (
              <label className="-mb-1 flex w-fit cursor-pointer items-center gap-2 text-[13px] text-[var(--ink-700)]">
                <input type="checkbox" className="check" checked={allTicked} onChange={() => setSelected(allTicked ? new Set() : new Set(inbounds.map((i) => i.id)))} />
                {t("inbounds.exitBulk.all")}
              </label>
            ) : null}
            <div className="grid gap-4 lg:grid-cols-2">
              {inbounds.map((i, idx) => (
                <section key={i.id} className={`card glass reveal flex flex-col${selected.has(i.id) ? " sel" : ""}`} style={{ "--i": idx } as React.CSSProperties}>
                  <div className="flex items-start justify-between gap-3">
                    <input type="checkbox" className="check mt-1 shrink-0" checked={selected.has(i.id)} onChange={() => toggle(i.id)} aria-label={t("inbounds.exitBulk.pick", { name: i.sub_name })} />
                    <div className="min-w-0 flex-1">
                      <h2 className="font-display truncate text-lg font-medium tracking-tight">{i.sub_name}</h2>
                      <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-[var(--ink-500)]">
                        <span>{i.preset === "custom" ? t("inbounds.customOf", { type: i.type }) : i.title}</span>
                        <span>·</span>
                        {/* Behind the node's shared 443 clients connect to 443; the inbound's own port is an inner one. */}
                        <span>{i.sni443 && node?.sni_router ? t("inbounds.portShared", { port: i.port }) : t("inbounds.port", { port: i.listen ? hostPort(i.listen, i.port) : i.port, network: i.network })}</span>
                        <span>·</span>
                        <span className="mono">{i.name}</span>
                      </div>
                      {i.tags.length > 0 ? (
                        <div className="mt-1.5 text-xs">
                          <TagChips tags={i.tags} />
                        </div>
                      ) : null}
                    </div>
                    <Switch
                      checked={i.enabled}
                      label={t("inbounds.toggle", { name: i.sub_name })}
                      disabled={patch.isPending}
                      onChange={(v) => patch.mutate({ id: i.id, body: { enabled: v } }, { onSuccess: () => toast.ok(v ? t("inbounds.enabled") : t("inbounds.disabled")) })}
                    />
                  </div>
                  <div className="mt-4 flex flex-wrap items-center gap-2">
                    {!i.enabled ? (
                      <Pill tone="off">{t("inbounds.off")}</Pill>
                    ) : i.status === "ok" ? (
                      <Pill tone="ok">{t("inbounds.working")}</Pill>
                    ) : i.status === "error" ? (
                      <Pill tone="bad">{t("inbounds.error")}</Pill>
                    ) : (
                      <Pill tone="off">{t("inbounds.checking")}</Pill>
                    )}
                    {i.shared ? (
                      <span title={t("inbounds.sharedWarn")}>
                        <Pill tone="warn">{t("inbounds.sharedKey")}</Pill>
                      </span>
                    ) : null}
                    {hopPorts(i.port) > MAX_HOP_PORTS ? (
                      <span title={t("inbounds.wideRangeWarn", { n: hopPorts(i.port), mb: hopMemoryMB(hopPorts(i.port)), max: MAX_HOP_PORTS })}>
                        <Pill tone="warn">{t("inbounds.wideRange", { n: hopPorts(i.port) })}</Pill>
                      </span>
                    ) : null}
                    {i.dest ? <span className="text-xs text-[var(--ink-500)]">{t("inbounds.maskedAs", { dest: maskedAs(i) })}</span> : null}
                  </div>
                  {i.apps.length > 0 && i.apps.length < 5 ? (
                    <p className="mt-2 text-xs text-[var(--ink-500)]">{t("inbounds.appsLine", { list: i.apps.map((a) => tMaybe(`inbounds.apps.${a}`) ?? a).join(", ") })}</p>
                  ) : null}
                  {i.enabled && i.node_cert && nodes.data?.find((n) => n.id === i.node_id)?.tls?.pinned ? (
                    <p className="mt-2 text-xs text-[var(--ink-500)]">{t("certs.pinnedNote")}</p>
                  ) : null}
                  {i.status === "error" && i.error ? (
                    <p className="mt-3 text-[13px] text-[var(--berry-600)]" role="alert">
                      {listenerError(i.error)}
                    </p>
                  ) : null}
                  <AutoInfo i={i} />
                  <SNIClashInfo i={i} />
                  <div className="flex-1" aria-hidden />
                  <div className="mt-4 flex gap-2 border-t border-[var(--hairline)] pt-4">
                    <Button size="sm" onClick={() => setEditing(i)}>
                      <Pencil size={16} aria-hidden /> {t("inbounds.configure")}
                    </Button>
                    <Button size="sm" onClick={() => setCopying(i)}>
                      <Copy size={16} aria-hidden /> {t("inbounds.copy.button")}
                    </Button>
                    <Button size="sm" variant="danger" onClick={() => setRemoving(i)}>
                      <Trash2 size={16} aria-hidden /> {t("common.delete")}
                    </Button>
                  </div>
                </section>
              ))}
            </div>
            </>
          )
        }
      </QueryBoundary>
      <AddDrawer open={adding} onOpenChange={setAdding} nodeId={nodeId} nodeName={multi && node ? nodeLabel(node) : undefined} />
      <EditDrawer inbound={editing} onClose={() => setEditing(null)} />
      <CopyDrawer inbound={copying} onClose={() => setCopying(null)} />
      <ServerOrderDrawer open={ordering} onClose={() => setOrdering(false)} />
      <ExitBar chosen={chosen} nodes={nodes.data ?? []} clear={() => setSelected(new Set())} />
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && setRemoving(null)}
        title={t("inbounds.deleteTitle", { name: removing?.sub_name ?? "" })}
        text={t("inbounds.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing.id)}
      />
    </>
  );
}

/** Others of the node that ask for this connection's name behind the shared 443 where the router cannot tell them apart. */
function SNIClashInfo({ i }: { i: Inbound }) {
  const c = i.sni_clash;
  if (!i.enabled || !c) return null;
  return (
    <p className="mt-3 text-[13px] text-[var(--berry-600)]" role="alert">
      {t(`inbounds.sniClash.${c.fix}`, { with: c.with.join(", ") })}
    </p>
  );
}

/** What the automatic fixes see and last did for a connection. */
function AutoInfo({ i }: { i: Inbound }) {
  const a = i.auto;
  // Cut off on the apps' word: the devices' activity may show nobody cut off at all.
  const byReports = a.reports?.cut_off ? a.reports : undefined;
  return (
    <>
      {i.enabled && a.cut_off ? (
        <div className="mt-3 flex flex-col items-start gap-1.5" role="status">
          {a.blocked > 0 || !byReports ? (
            <Pill tone="warn">{a.reached ? t("inbounds.cutOffOf", { n: a.blocked, total: a.blocked + a.reached }) : t("inbounds.cutOff", { n: a.blocked })}</Pill>
          ) : null}
          {byReports ? <Pill tone="warn">{t("inbounds.reportsCutOff", { n: byReports.blocked, networks: byReports.networks })}</Pill> : null}
          {a.stuck ? <span className="text-xs text-[var(--ink-500)]">{t(`inbounds.stuck.${a.stuck}`)}</span> : null}
        </div>
      ) : null}
      {i.enabled && a.target_ok === false ? (
        <p className="mt-3 text-[13px] text-[var(--berry-600)]" role="alert">
          {t("inbounds.targetDown", { reason: tMaybe(`inbounds.targetErr.${a.target_error ?? ""}`) ?? a.target_error ?? "" })}
        </p>
      ) : null}
      {a.last ? (
        <div className="mt-3 text-xs text-[var(--ink-500)]">
          <p>
            {t(a.last.kind === "port" ? "inbounds.lastPort" : "inbounds.lastSni", { old: a.last.old, new: a.last.new, ago: ago(a.last.at) })} · {t(`inbounds.reason.${a.last.reason}`)}
          </p>
          {whyLines(a.last.why).map((line) => (
            <p key={line} className="mt-1">
              {line}
            </p>
          ))}
        </div>
      ) : null}
    </>
  );
}
