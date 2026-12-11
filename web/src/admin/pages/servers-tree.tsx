// The servers as a tree, a node and its protocols under it: what a tariff includes, what a
// server group holds and what a client may use are picked the same way.
import { useId, type ReactNode } from "react";
import { errorText, type Inbound } from "../../api/client";
import { useInbounds, useNodes } from "../../api/hooks";
import { Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { nodeLabel } from "../../lib/node-label";
import { groupByNode } from "./nodes/protocols-model";
import { nodeBox, shownNodes, ticked, withInbound, withNode, type NodeState, type ServersDraft } from "./servers-tree-model";

/** A node's id and its protocols, nodes in the order the protocols come. */
export type NodeInbounds = [number, Inbound[]];

export function byNode(inbounds: readonly Inbound[] | undefined): NodeInbounds[] {
  return Array.from(groupByNode(inbounds ?? []), ([id, list]) => [id, [...list]]);
}

export function ServersTree({
  nodes,
  nodeState,
  onNode,
  checked,
  onInbound,
  aside,
  nodeHint = t("pools.wholeNode"),
  nodeDisabled,
  emptyHint,
}: {
  nodes: NodeInbounds[];
  nodeState: (id: number, list: Inbound[]) => NodeState;
  onNode: (id: number, list: Inbound[], on: boolean) => void;
  checked: (i: Inbound) => boolean;
  onInbound: (i: Inbound, list: Inbound[], on: boolean) => void;
  /** A note at the end of a protocol's row. */
  aside?: (i: Inbound) => ReactNode;
  nodeHint?: string;
  /** A node whose own checkbox has nothing to take. */
  nodeDisabled?: (id: number, list: Inbound[]) => boolean;
  /** What a node with no protocols shows under its box. */
  emptyHint?: string;
}) {
  const uid = useId();
  const all = useNodes();
  return (
    <div className="flex flex-col gap-2">
      {nodes.map(([id, list]) => {
        const node = all.data?.find((n) => n.id === id);
        const label = node ? nodeLabel(node) : `#${id}`;
        const state = nodeState(id, list);
        const off = nodeDisabled?.(id, list) ?? false;
        const empty = list.length === 0;
        const emptyId = `${uid}-empty-${id}`;
        return (
          <fieldset key={id} className="panel-soft px-3 py-2">
            <legend className="sr-only">{label}</legend>
            <label className={`flex items-center gap-2 py-1.5 text-[13px] font-semibold ${off ? "text-[var(--ink-400)]" : ""}`}>
              <input
                type="checkbox"
                className="check"
                disabled={off}
                checked={state === "on"}
                aria-describedby={empty ? emptyId : undefined}
                ref={(el) => {
                  if (el) el.indeterminate = state === "some";
                }}
                onChange={(e) => onNode(id, list, e.target.checked)}
              />
              <span className="min-w-0 flex-1 truncate">{label}</span>
              <span className="text-xs font-normal text-[var(--ink-500)]">{nodeHint}</span>
            </label>
            {empty ? (
              <p id={emptyId} className="border-t border-[var(--hairline)] py-2 pl-6 text-xs text-[var(--ink-500)]">
                {emptyHint}
              </p>
            ) : (
              <ul className="border-t border-[var(--hairline)] pt-1">
                {list.map((i) => (
                  <li key={i.id}>
                    <label className="flex items-center gap-2 py-1.5 pl-6 text-[13px]">
                      <input type="checkbox" className="check" checked={checked(i)} onChange={(e) => onInbound(i, list, e.target.checked)} />
                      <span className="min-w-0 flex-1 truncate">
                        {i.sub_name || i.title}
                        <span className="text-xs text-[var(--ink-500)]">
                          {" "}
                          · {i.port}/{i.network}
                          {i.enabled ? "" : ` · ${t("servers.off")}`}
                        </span>
                      </span>
                      {aside?.(i)}
                    </label>
                  </li>
                ))}
              </ul>
            )}
          </fieldset>
        );
      })}
    </div>
  );
}

/**
 * The servers a tariff or a client group chose, in a tree. A node ticked is whole, the protocols
 * added to it later included; so is a node once every protocol of it is ticked, its only one too.
 * A protocol ticked while another of its node is not is just that one; unticking one protocol of
 * a whole node keeps the others, each alone. A node chosen whole that has no protocols now shows
 * too, so that it can be seen and unticked. What was saved shows as saved: a node's protocols
 * saved one by one stay so until a box of that node is clicked.
 */
function TariffServersTree({ nodes, value, onChange }: { nodes: NodeInbounds[]; value: ServersDraft; onChange: (d: ServersDraft) => void }) {
  return (
    <ServersTree
      nodes={shownNodes(nodes, value)}
      nodeState={(id, list) => nodeBox(value, id, list)}
      onNode={(id, list, on) => onChange(withNode(value, id, list, on))}
      checked={(i) => ticked(value, i)}
      onInbound={(i, list, on) => onChange(withInbound(value, i, list, on))}
      nodeHint={t("servers.wholeNode")}
      emptyHint={t("servers.emptyNode")}
    />
  );
}

/**
 * The "Chosen" servers of a tariff or a client group, as their forms show them: the tree once
 * the protocols are read, their error when they are not. With no protocols on the panel the tree
 * still shows the nodes chosen whole, so that they can be unticked; with none of those either,
 * it says there is nothing to choose.
 */
export function ChosenServersTree({ value, onChange }: { value: ServersDraft; onChange: (d: ServersDraft) => void }) {
  const inbounds = useInbounds();
  if (inbounds.isPending) return <Skeleton className="mt-2" style={{ height: 96 }} />;
  if (inbounds.isError) {
    return (
      <p className="mt-2 text-xs text-[var(--berry-600)]" role="alert">
        {errorText(inbounds.error)}
      </p>
    );
  }
  if (inbounds.data.length === 0 && value.nodes.size === 0) return <p className="mt-2 text-xs text-[var(--ink-500)]">{t("pools.noInbounds")}</p>;
  return (
    <div className="mt-2">
      <TariffServersTree nodes={byNode(inbounds.data)} value={value} onChange={onChange} />
    </div>
  );
}
