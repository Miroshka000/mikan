import * as Menu from "@radix-ui/react-dropdown-menu";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Globe, X } from "lucide-react";
import { api, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { FloatingBar } from "../../../components/layout";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { exitDoneText, exitErrorText, exitNodeMark, refreshExits } from "../node-cascade-exit";
import { useWarp } from "../node-warp";
import { exitChangeNodes, exitProblem, inboundRoute, routeFields, type ExitRoute } from "./exit-state";
import { exitLabel, exitProblemText } from "./exit-text";

type Node = Schemas["NodeInfo"];

/** A change of the way out of the ticked inbounds: the route, and the inbounds as they were. */
type ExitChoice = { route: ExitRoute; inbounds: readonly Inbound[] };

const WARP: ExitRoute = { outbound: "warp" };

/** Where the ticked inbounds leave to the internet, set for all of them at once. */
export function ExitBar({ chosen, nodes, clear }: { chosen: Inbound[]; nodes: Node[]; clear: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const n = chosen.length;
  const set = useMutation({
    mutationFn: ({ route, inbounds }: ExitChoice) => unwrap(api.POST("/api/v1/inbounds/exit", { body: { ids: inbounds.map((i) => i.id), ...routeFields(route) } })),
    onSuccess: (rows, { route, inbounds }) => {
      toast.ok(exitDoneText(rows.length, route, nodes));
      void refreshExits(qc, exitChangeNodes(inbounds.map((i) => ({ node_id: i.node_id, before: inboundRoute(i), after: route }))));
      clear();
    },
    onError: (e) => {
      // The API names the inbound that stopped the change.
      toast.error(exitErrorText(e));
      void qc.invalidateQueries({ queryKey: qk.inbounds });
    },
  });
  const run = (route: ExitRoute) => set.mutate({ route, inbounds: chosen });
  // An inbound cannot leave through the node it is on.
  const from = [...new Set(chosen.map((i) => i.node_id))];
  const exits = nodes.filter((x) => !from.includes(x.id));
  return (
    <FloatingBar open={n > 0} className="bulk-bar" label={t("inbounds.exitBulk.label")}>
      <span className="num mr-2 font-semibold whitespace-nowrap">{t("inbounds.exitBulk.selected", { n })}</span>
      <Menu.Root>
        <Menu.Trigger asChild>
          <Button size="sm" loading={set.isPending} disabled={set.isPending}>
            <Globe size={16} aria-hidden />
            <span>{t("inbounds.outbound")}</span>
          </Button>
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Content className="menu glass-strong max-h-[60vh] max-w-[360px] overflow-y-auto" side="top" align="center" sideOffset={8}>
            <Menu.Item className="menu-item" onSelect={() => run({ outbound: "direct" })}>
              {t("inbounds.outboundDirect")}
            </Menu.Item>
            <Menu.Item className="menu-item h-auto min-h-9 py-2" onSelect={() => run(WARP)}>
              <span className="flex min-w-0 flex-col gap-1">
                <span>{t("inbounds.exitBulk.warp")}</span>
                {from.map((id) => (
                  <WarpNote key={id} nodeId={id} nodes={nodes} named={from.length > 1} />
                ))}
              </span>
            </Menu.Item>
            {exits.length > 0 ? (
              <>
                <Menu.Separator className="menu-sep" />
                <Menu.Label className="px-3 py-1 text-xs text-[var(--ink-500)]">{t("inbounds.outboundNode")}</Menu.Label>
                {exits.map((x) => (
                  <Menu.Item key={x.id} className="menu-item" disabled={!x.enabled} onSelect={() => run({ outbound: "node", exit_node_id: x.id })}>
                    <span className="min-w-0 flex-1 truncate">{nodeLabel(x)}</span>
                    <ExitMark node={x} nodes={nodes} />
                  </Menu.Item>
                ))}
              </>
            ) : null}
          </Menu.Content>
        </Menu.Portal>
      </Menu.Root>
      <button type="button" className="icon-btn" aria-label={t("inbounds.exitBulk.clear")} disabled={set.isPending} onClick={clear}>
        <X size={16} />
      </button>
    </FloatingBar>
  );
}

/** An exit node through which traffic would not get out: off (its item cannot be picked, so it stays quiet), or not answering. */
function ExitMark({ node, nodes }: { node: Node; nodes: Node[] }) {
  const mark = exitNodeMark(node, nodes);
  if (!mark) return null;
  return <span className={node.enabled ? "text-xs text-[var(--berry-600)]" : "text-xs text-[var(--ink-500)]"}>{mark}</span>;
}

/**
 * WARP of a node of the ticked inbounds that would not carry their traffic; named when they are
 * on several nodes. It lives in the open menu only, so WARP is asked about only then.
 */
function WarpNote({ nodeId, nodes, named }: { nodeId: number; nodes: Node[]; named: boolean }) {
  const warp = useWarp(nodeId);
  const problem = exitProblem(WARP, nodes, warp.data);
  if (!problem) return null;
  const text = exitProblemText(problem, WARP, nodes);
  return (
    <span className="text-xs whitespace-normal text-[var(--honey-600)]">
      {named ? `${exitLabel({ outbound: "node", exit_node_id: nodeId }, nodes)}: ${text}` : text}
    </span>
  );
}
