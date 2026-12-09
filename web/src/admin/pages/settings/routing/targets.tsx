import type { ReactNode } from "react";
import { useInboundSchema, useInbounds, useLocalNode, useNodes } from "../../../../api/hooks";
import { Select } from "../../../../components/select";
import { t } from "../../../../i18n";
import { TARGETS } from "./model";
import { serverKind, serverTargets, withValue, type ServerTargets } from "./rule-model";

/** A place a service or a list goes: "" (as the mode sends it), vpn, direct, block or a target of servers. */
export type Target = { id: string; label: string };

const KINDS = ["nodes", "inbounds", "protos"] as const;

/**
 * The panel's targets of servers: its nodes, connections and the protocols they have
 * (rule-model.serverTargets). Loading until the schema too is read: it titles the protocols.
 */
export function useServerTargets(): ServerTargets & { loading: boolean } {
  const nodes = useNodes();
  const inbounds = useInbounds();
  const schema = useInboundSchema();
  const localNode = useLocalNode();
  return { ...serverTargets(nodes.data ?? [], inbounds.data ?? [], schema.data ?? [], t("settings.routesThisServer"), localNode), loading: nodes.isPending || inbounds.isPending || schema.isPending };
}

/** How a saved target of servers the panel has not is shown: a node or a connection deleted since, a protocol no connection has. */
const goneLabel = (kind: keyof ServerTargets, id: string) => t(`settings.routesGone.${kind}`, { id });

/** A target of servers as a column or a menu of the board names it: its kind and label, or as gone. */
export function serverLabel(servers: ServerTargets, id: string): string {
  const kind = serverKind(id);
  if (!kind) return id;
  const own = servers[kind].find((x) => x.id === id);
  return own ? t(`settings.routesTargetOf.${kind}`, { name: own.label }) : goneLabel(kind, id.slice(id.indexOf(":") + 1));
}

/**
 * The places the services board has columns for: the policies, then a server of each node;
 * servers are all the targets of servers, for the services sent to a connection or a protocol.
 */
export function useTargets(): { targets: Target[]; servers: ServerTargets; loading: boolean } {
  const { loading, ...servers } = useServerTargets();
  return {
    targets: [...TARGETS.map((x) => ({ id: x.id, label: t(x.label) })), ...servers.nodes.map((n) => ({ id: n.id, label: serverLabel(servers, n.id) }))],
    servers,
    loading,
  };
}

/**
 * The targets of servers as a select's groups, the nodes, the connections and the protocols, a
 * kind of none left out; value among them even when gone. While the panel's are loading (loading)
 * nothing is known gone yet: value shows as it is written.
 */
export function serverOptions(servers: ServerTargets, value: string, loading: boolean): ReactNode[] {
  const shown = withValue(servers, value, loading ? () => value : goneLabel);
  return KINDS.filter((kind) => shown[kind].length).map((kind) => (
    <optgroup key={kind} label={t(`settings.routesTargetGroups.${kind}`)}>
      {shown[kind].map((x) => (
        <option key={x.id} value={x.id}>
          {x.label}
        </option>
      ))}
    </optgroup>
  ));
}

/** The select of a target of a list; follow: with "as the mode sends it" (a service has it, a list does not). */
export function TargetSelect({ id, value, onChange, label, follow = true, className }: { id: string; value: string; onChange: (v: string) => void; label?: string; follow?: boolean; className?: string }) {
  const { loading, ...servers } = useServerTargets();
  return (
    <Select id={id} className={className ?? "input max-w-[220px]"} value={value} onChange={(e) => onChange(e.target.value)} aria-label={label}>
      <optgroup label={t("settings.routesTargetGroups.policies")}>
        {TARGETS.filter((x) => follow || x.id).map((x) => (
          <option key={x.id} value={x.id}>
            {t(x.label)}
          </option>
        ))}
      </optgroup>
      {serverOptions(servers, value, loading)}
    </Select>
  );
}
