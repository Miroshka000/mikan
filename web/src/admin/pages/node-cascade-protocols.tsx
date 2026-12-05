// The main block of «Выход и каскад»: where the clients of the node's protocols leave to the
// internet, for all of them at once or one by one. A pick applies at once (POST
// /inbounds/exit), the way the bulk bar of the protocols does; the node's check through an
// exit node shows under the protocols that leave through it.
import { useMutation, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import clsx from "clsx";
import { useReducedMotion } from "motion/react";
import { RefreshCw } from "lucide-react";
import { useCallback, useId, useMemo, useRef, useState } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../api/client";
import { qk, useInbounds, useNodes } from "../../api/hooks";
import { QueryBoundary } from "../../components/query";
import { Select } from "../../components/select";
import { useToast } from "../../components/toast";
import { Button, Field, Skeleton, Spinner } from "../../components/ui";
import { t } from "../../i18n";
import { exitOf, ipVersionBody, sharedRoute } from "./cascade-model";
import { exitChangeNodes, inboundRoute, routeFields, sameRoute, type ExitRoute, type WarpState } from "./inbound/exit-state";
import { exitDoneText, exitErrorText, ExitPicker, ExitWarning, ProbeLine, refreshExits } from "./node-cascade-exit";
import { CASCADE_IP_VERSIONS, cascadeIPVersion, type CascadeIPVersion } from "./nodes/ipv6-fields";
import { useWarp } from "./node-warp";

type Cascade = Schemas["CascadeView"];
type Node = Schemas["NodeInfo"];

/** A pick of the way out: for every protocol of the node, or for one of them. */
type ExitPick = { origin: "all" | number; route: ExitRoute; inbounds: readonly Inbound[] };

function useExitPick(nodes: readonly Node[] | undefined) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ route, inbounds }: ExitPick) => unwrap(api.POST("/api/v1/inbounds/exit", { body: { ids: inbounds.map((i) => i.id), ...routeFields(route) } })),
    onSuccess: (rows, { route, inbounds }) => {
      toast.ok(exitDoneText(rows.length, route, nodes));
      // Returned: the control shows the pick until the protocols are back with it.
      return refreshExits(qc, exitChangeNodes(inbounds.map((i) => ({ node_id: i.node_id, before: inboundRoute(i), after: route }))));
    },
  });
}

type ExitPickMutation = ReturnType<typeof useExitPick>;

/** The route a control is sending now, while it is. */
const sending = (pick: ExitPickMutation, origin: ExitPick["origin"]): ExitRoute | null => (pick.isPending && pick.variables.origin === origin ? pick.variables.route : null);

/** What a control's last pick was refused with. */
const refusal = (pick: ExitPickMutation, origin: ExitPick["origin"]): string | undefined => (pick.isError && pick.variables.origin === origin ? exitErrorText(pick.error) : undefined);

export function ProtocolExits({ nodeId, cascade, focusInbound }: { nodeId: number; cascade: UseQueryResult<Cascade>; focusInbound?: number }) {
  const inbounds = useInbounds();
  const nodes = useNodes();
  const pick = useExitPick(nodes.data);
  const own = useMemo(() => (inbounds.data ?? []).filter((i) => i.node_id === nodeId), [inbounds.data, nodeId]);
  // Asking for WARP asks the node: only for its warning under a protocol that leaves through it.
  const warp = useWarp(nodeId, own.some((i) => i.outbound === "warp"));
  const headingId = useId();
  return (
    <section className="mb-6" aria-labelledby={headingId}>
      <div className="mb-1 flex min-h-9 items-center justify-between gap-2">
        <h3 id={headingId} className="text-[13px] font-semibold">
          {t("cascade.protocols.title")}
        </h3>
        {cascade.data?.exits.length ? (
          <Button size="sm" variant="ghost" loading={cascade.isFetching} onClick={() => void cascade.refetch()}>
            <RefreshCw size={14} aria-hidden /> {t("cascade.check")}
          </Button>
        ) : null}
      </div>
      <p className="mb-3 text-xs text-[var(--ink-500)]">{t("cascade.protocols.hint")}</p>
      <QueryBoundary query={inbounds} pending={<RowsSkeleton />}>
        {() =>
          own.length === 0 ? (
            <p className="text-[13px] text-[var(--ink-500)]">{t("cascade.protocols.none")}</p>
          ) : (
            <ExitList own={own} nodeId={nodeId} nodes={nodes.data} warp={warp.data} cascade={cascade} pick={pick} focusInbound={focusInbound} />
          )
        }
      </QueryBoundary>
      {cascade.data ? <IPVersionField nodeId={nodeId} c={cascade.data} /> : null}
    </section>
  );
}

function RowsSkeleton() {
  return (
    <div className="flex flex-col gap-3" aria-hidden>
      {[0, 1, 2].map((i) => (
        <Skeleton key={i} style={{ height: 72, borderRadius: 16 }} />
      ))}
    </div>
  );
}

/**
 * Brings the protocol the drawer was opened for into view once its row is there, and gives the
 * row the focus, so Tab goes on to its own way out. Once: a refetch of the list leaves it be.
 */
function useFocusedRow() {
  const reduce = useReducedMotion();
  const done = useRef(false);
  return useCallback(
    (el: HTMLLIElement | null) => {
      if (!el || done.current) return;
      done.current = true;
      el.scrollIntoView({ block: "nearest", behavior: reduce ? "auto" : "smooth" });
      el.focus({ preventScroll: true });
    },
    [reduce],
  );
}

type ListProps = {
  own: readonly Inbound[];
  nodeId: number;
  nodes: readonly Node[] | undefined;
  warp: WarpState | undefined;
  cascade: UseQueryResult<Cascade>;
  pick: ExitPickMutation;
  focusInbound?: number;
};

function ExitList({ own, nodeId, nodes, warp, cascade, pick, focusInbound }: ListProps) {
  const focusRef = useFocusedRow();
  return (
    <>
      {own.length > 1 ? <AllExits own={own} nodeId={nodeId} nodes={nodes} pick={pick} /> : null}
      <ul className="row-list">
        {own.map((i) => (
          <ProtocolRow
            key={i.id}
            inbound={i}
            nodeId={nodeId}
            nodes={nodes}
            warp={warp}
            c={cascade.data}
            probing={cascade.isPending}
            pick={pick}
            focusRef={i.id === focusInbound ? focusRef : undefined}
          />
        ))}
      </ul>
    </>
  );
}

/** «Через ноду» pressed, the exit node not chosen yet. */
const CHOOSING: ExitRoute = { outbound: "node", exit_node_id: 0 };

/** A saved way out as a value to compare: the exit node only with a way through one; "" for ways that differ. */
const routeKey = (r: ExitRoute | null): string => (r ? `${r.outbound}:${r.outbound === "node" ? r.exit_node_id : ""}` : "");

/**
 * A way out applied as soon as it is whole: «Через ноду» waits for the exit node. While a pick
 * is on its way the control shows it, and every control waits: two picks at once could cross.
 */
function ApplyExit({
  saved,
  pending,
  onApply,
  nodes,
  nodeId,
  label,
  selectLabel,
  busy,
}: {
  saved: ExitRoute | null;
  pending: ExitRoute | null;
  onApply: (route: ExitRoute) => void;
  nodes: readonly Node[] | undefined;
  nodeId: number;
  label: string;
  selectLabel?: string;
  busy: boolean;
}) {
  // The saved way out «Через ноду» was pressed against: once another is saved (a pick for all
  // the protocols, a refetch) the half-made choice no longer applies.
  const [choosingOn, setChoosingOn] = useState<string | null>(null);
  const choosing = choosingOn === routeKey(saved);
  const change = (route: ExitRoute) => {
    if (route.outbound === "node" && !route.exit_node_id) {
      setChoosingOn(routeKey(saved));
      return;
    }
    setChoosingOn(null);
    if (!saved || !sameRoute(route, saved)) onApply(route);
  };
  return <ExitPicker value={pending ?? (choosing ? CHOOSING : saved)} onChange={change} nodes={nodes} from={nodeId} label={label} selectLabel={selectLabel} disabled={busy} />;
}

function Refused({ text }: { text: string | undefined }) {
  if (!text) return null;
  return (
    <p className="mt-2 text-xs text-[var(--berry-600)]" role="alert">
      {text}
    </p>
  );
}

function AllExits({ own, nodeId, nodes, pick }: { own: readonly Inbound[]; nodeId: number; nodes: readonly Node[] | undefined; pick: ExitPickMutation }) {
  const saved = sharedRoute(own);
  const pending = sending(pick, "all");
  return (
    <div className="panel-soft mb-2 p-3">
      <div className="mb-2 flex items-center gap-2 text-[13px] font-medium text-[var(--ink-700)]">
        {t("cascade.protocols.all")}
        {pending ? <Spinner size={14} /> : null}
      </div>
      <ApplyExit
        saved={saved}
        pending={pending}
        onApply={(route) => pick.mutate({ origin: "all", route, inbounds: own })}
        nodes={nodes}
        nodeId={nodeId}
        label={t("cascade.protocols.all")}
        busy={pick.isPending}
      />
      {saved ? null : <p className="mt-2 text-xs text-[var(--ink-500)]">{t("cascade.protocols.mixed")}</p>}
      <Refused text={refusal(pick, "all")} />
    </div>
  );
}

type RowProps = {
  inbound: Inbound;
  nodeId: number;
  nodes: readonly Node[] | undefined;
  warp: WarpState | undefined;
  c: Cascade | undefined;
  probing: boolean;
  pick: ExitPickMutation;
  focusRef?: (el: HTMLLIElement | null) => void;
};

function ProtocolRow({ inbound, nodeId, nodes, warp, c, probing, pick, focusRef }: RowProps) {
  const saved = inboundRoute(inbound);
  const pending = sending(pick, inbound.id);
  const name = inbound.sub_name;
  return (
    <li ref={focusRef} tabIndex={focusRef ? -1 : undefined} aria-current={focusRef ? true : undefined} className={clsx("py-3", focusRef && "-mx-3 rounded-2xl bg-[var(--mikan-50)] px-3")}>
      <div className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="min-w-0 truncate text-[13px] font-medium">{name}</span>
        <span className="text-xs text-[var(--ink-500)]">
          {inbound.preset === "custom" ? t("inbounds.customOf", { type: inbound.type }) : inbound.title} · <span className="mono">{inbound.name}</span>
          {inbound.enabled ? null : ` · ${t("inbounds.off")}`}
        </span>
        {pending ? <Spinner size={14} /> : null}
      </div>
      <ApplyExit
        saved={saved}
        pending={pending}
        onApply={(route) => pick.mutate({ origin: inbound.id, route, inbounds: [inbound] })}
        nodes={nodes}
        nodeId={nodeId}
        label={t("cascade.protocols.exitOf", { name })}
        selectLabel={t("cascade.protocols.exitNodeOf", { name })}
        busy={pick.isPending}
      />
      {saved.outbound === "node" ? <ProbeLine exit={exitOf(c, saved)} loading={probing} /> : null}
      <ExitWarning compact route={saved} nodes={nodes} warp={warp} />
      <Refused text={refusal(pick, inbound.id)} />
    </li>
  );
}

/**
 * The IP version of the node's links to the next node of a chain. Only a server that reports
 * it gets it (M1): an unknown field fails the whole PATCH. The body takes the relay's route as
 * it is, which it requires.
 */
function IPVersionField({ nodeId, c }: { nodeId: number; c: Cascade }) {
  const qc = useQueryClient();
  const toast = useToast();
  const id = useId();
  const save = useMutation({
    mutationFn: ({ body }: { version: CascadeIPVersion; body: Schemas["CascadePatchInputBody"] }) =>
      unwrap(api.PATCH("/api/v1/nodes/{id}/cascade", { params: { path: { id: nodeId } }, body })),
    onSuccess: (view) => {
      // The answer is this node's cascade, fresh; the lists that show the cascades follow.
      qc.setQueryData(qk.cascade(nodeId), view);
      void refreshExits(qc, []);
      toast.ok(t("cascade.ipVersion.saved"));
    },
  });
  const now = cascadeIPVersion(c);
  if (!now.supported) return null;
  const change = (value: string) => {
    const version = CASCADE_IP_VERSIONS.find((v) => v === value);
    const body = version && ipVersionBody(c, version);
    if (version && body) save.mutate({ version, body });
  };
  return (
    <div className="mt-4">
      <Field label={t("cascade.ipVersion.label")} htmlFor={id} hint={t("cascade.ipVersion.hint")} error={save.isError ? errorText(save.error) : undefined}>
        <Select id={id} className="input max-w-[320px]" value={save.isPending ? save.variables.version : now.value} disabled={save.isPending} onChange={(e) => change(e.target.value)}>
          {CASCADE_IP_VERSIONS.map((v) => (
            <option key={v} value={v}>
              {t(`cascade.ipVersion.options.${v}`)}
            </option>
          ))}
        </Select>
      </Field>
    </div>
  );
}
