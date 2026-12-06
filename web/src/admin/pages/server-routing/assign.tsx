// «Назначение на ноды»: each node's profiles in the order their rules run, each switched on or
// off there, and how the node applied them by its last report: the rules in force, what it
// left out and why, whether it sniffs the names of sites for the rules, its geo bases; and
// what the panel sees wrong (an old node, a silent one, a base still on its way).
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Server, TriangleAlert, X } from "lucide-react";
import { useId } from "react";
import { errorText, type Schemas } from "../../../api/client";
import { qk, routingActions, useNodeRouting, useNodes, useRoutingGeo, useRoutingProfiles } from "../../../api/hooks";
import { CardHead } from "../../../components/layout";
import { QueryBoundary } from "../../../components/query";
import { Select } from "../../../components/select";
import { Switch } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { EmptyState, ErrorState, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import type { RoutingAddress } from "../../search";
import { NodeStatus } from "../nodes/card";
import { moved } from "../settings/sub-page/reorder";
import { MAX_NODE_PROFILES, routeTarget, ruleIndex, switchedAssigned, withAssigned, withoutAssigned, type Assigned, type Profile } from "./model";
import { useRoutingNames } from "./names";
import { ruleName } from "./rules";
import { targetLabel, type Names } from "./text";

type Node = Schemas["NodeInfo"];
type View = Schemas["NodeRoutingView"];
type Go = (a: RoutingAddress) => void;

export function AssignTab({ go }: { go: Go }) {
  const nodes = useNodes();
  const profiles = useRoutingProfiles();
  const names = useRoutingNames(profiles.data);
  return (
    <QueryBoundary query={nodes} pending={<Skeleton style={{ height: 220, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
      {(list) =>
        list.length === 0 ? (
          <section className="card glass">
            <EmptyState icon={Server} title={t("nodes.emptyTitle")} text={t("nodes.emptyText")} />
          </section>
        ) : (
          <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-2">
            {list.map((n) => (
              <NodeCard key={n.id} node={n} profiles={profiles.data ?? []} names={names} go={go} />
            ))}
          </div>
        )
      }
    </QueryBoundary>
  );
}

/** The node's list sent whole (PUT), the answer kept as the node's view; the profiles' own lists of nodes are read again. */
function useNodeProfiles(node: Node) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (profiles: Assigned[]) => routingActions.setNodeProfiles({ node: node.id, profiles }),
    onSuccess: (view) => qc.setQueryData(qk.nodeRouting(node.id), view),
    onError: (e) => toast.error(errorText(e)),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

function NodeCard({ node, profiles, names, go }: { node: Node; profiles: Profile[]; names: Names; go: Go }) {
  const view = useNodeRouting(node.id);
  const save = useNodeProfiles(node);
  return (
    <section className="card glass min-w-0">
      <CardHead title={nodeLabel(node)} sub={node.host || undefined} aside={<NodeStatus n={node} />} />
      {view.data ? (
        <>
          <Warnings view={view.data} />
          <AssignedList list={view.data.profiles} profiles={profiles} busy={save.isPending} onChange={(next) => save.mutate(next)} go={go} />
          <NodeReport view={view.data} profiles={profiles} names={names} />
        </>
      ) : view.isError ? (
        <ErrorState text={errorText(view.error)} onRetry={() => void view.refetch()} />
      ) : (
        <Skeleton style={{ height: 96 }} />
      )}
    </section>
  );
}

/** What the panel sees wrong with the node's routing besides what the node reports. */
function Warnings({ view }: { view: View }) {
  if (view.warnings.length === 0) return null;
  return (
    <div className="mb-3 flex flex-col gap-2">
      {view.warnings.map((w) => (
        <p key={`${w.code}-${w.kind ?? ""}`} className="banner warn" role="status">
          <TriangleAlert size={16} className="shrink-0" aria-hidden />
          <span className="min-w-0">{t(`serverRouting.nodes.warning.${w.code}`, { kind: w.kind ?? "" })}</span>
        </p>
      ))}
    </div>
  );
}

/** The node's profiles in order: each with its switch, moved a place up or down, taken off; a profile added last. */
function AssignedList({ list, profiles, busy, onChange, go }: { list: Assigned[]; profiles: Profile[]; busy: boolean; onChange: (next: Assigned[]) => void; go: Go }) {
  const id = useId();
  const nameOf = (pid: number) => profiles.find((p) => p.id === pid)?.name ?? t("serverRouting.gone", { id: pid });
  const free = profiles.filter((p) => !list.some((x) => x.profile_id === p.id));
  return (
    <>
      {list.length ? (
        <ol className="rt-members mb-2">
          {list.map((a, i) => (
            <li key={a.profile_id}>
              <span className="num w-5 text-xs text-[var(--ink-500)]">{i + 1}</span>
              <button type="button" className="link-btn min-w-0 flex-1 truncate text-left" onClick={() => go({ profile: a.profile_id })}>
                {nameOf(a.profile_id)}
              </button>
              <Switch checked={a.enabled} disabled={busy} label={t("serverRouting.nodes.profileOn", { name: nameOf(a.profile_id) })} onChange={(v) => onChange(switchedAssigned(list, a.profile_id, v))} />
              <button type="button" className="icon-btn" disabled={busy || i === 0} aria-label={t("serverRouting.nodes.up", { name: nameOf(a.profile_id) })} onClick={() => onChange(moved(list, i, -1))}>
                <ArrowUp size={16} aria-hidden />
              </button>
              <button type="button" className="icon-btn" disabled={busy || i === list.length - 1} aria-label={t("serverRouting.nodes.down", { name: nameOf(a.profile_id) })} onClick={() => onChange(moved(list, i, 1))}>
                <ArrowDown size={16} aria-hidden />
              </button>
              <button type="button" className="icon-btn" disabled={busy} aria-label={t("serverRouting.nodes.remove", { name: nameOf(a.profile_id) })} onClick={() => onChange(withoutAssigned(list, a.profile_id))}>
                <X size={16} aria-hidden />
              </button>
            </li>
          ))}
        </ol>
      ) : (
        <p className="mb-2 text-[13px] text-[var(--ink-500)]">{t("serverRouting.nodes.none")}</p>
      )}
      {free.length && list.length < MAX_NODE_PROFILES ? (
        <Select id={id} className="input" value="" disabled={busy} aria-label={t("serverRouting.nodes.add")} onChange={(e) => e.target.value && onChange(withAssigned(list, Number(e.target.value)))}>
          <option value="" disabled>
            {t("serverRouting.nodes.add")}
          </option>
          {free.map((p) => (
            <option key={p.id} value={String(p.id)}>
              {p.name}
            </option>
          ))}
        </Select>
      ) : null}
    </>
  );
}

/** A skipped entry's subject: a rule by its profile and name, or an outbound of the routing by its name. */
function skippedName(s: Schemas["RoutingSkip"], rules: ReturnType<typeof ruleIndex>, names: Names): string {
  const at = s.rule ? rules.get(s.rule) : undefined;
  if (at) return t("serverRouting.nodes.skippedRule", { profile: at.profile.name, rule: ruleName(at.rule, at.place) });
  if (s.rule) return t("serverRouting.gone", { id: s.rule });
  const target = routeTarget(s.name ?? "");
  return target ? targetLabel(target, names) : (s.name ?? "");
}

/** How the node applied its routing by its last report: the rules in force, sniffing, its geo bases, what it left out. */
function NodeReport({ view, profiles, names }: { view: View; profiles: Profile[]; names: Names }) {
  const geo = useRoutingGeo();
  const s = view.status;
  if (!s) return view.profiles.length ? <p className="mt-3 text-xs text-[var(--ink-500)]">{t("serverRouting.nodes.noReport")}</p> : null;
  const rules = ruleIndex(profiles);
  const panel: Record<string, string | undefined> = { geosite: geo.data?.geosite.sha256, geoip: geo.data?.geoip.sha256 };
  const bases = Object.entries(s.geo ?? {}).map(([kind, sha]) => t(panel[kind] && panel[kind] === sha ? "serverRouting.nodes.geoSame" : "serverRouting.nodes.geoOther", { kind }));
  return (
    <div className="mt-3 border-t border-[var(--hairline)] pt-3 text-[13px]">
      <p className="text-[var(--ink-700)]">
        {[t("serverRouting.nodes.rules", { n: s.rules }), s.sniffing ? t("serverRouting.nodes.sniffing") : "", bases.length ? t("serverRouting.nodes.geo", { list: bases.join(", ") }) : ""].filter(Boolean).join(" · ")}
      </p>
      {s.skipped?.length ? (
        <ul className="mt-2 flex flex-col gap-1">
          {s.skipped.map((x, i) => (
            <li key={i} className="flex gap-2 text-xs text-[var(--honey-600)]">
              <TriangleAlert size={14} className="mt-[1px] shrink-0" aria-hidden />
              <span>
                {skippedName(x, rules, names)}: {t(`serverRouting.nodes.skip.${x.reason}`)}
              </span>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
