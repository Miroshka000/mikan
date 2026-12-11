// The second block of «Выход и каскад»: the relay, the node's hidden entry other nodes of a
// chain leave the internet through, where it sends their traffic next, and whether the node's
// routing rules take that traffic first. Folded while no node uses it and it sends nothing on:
// it matters once other nodes leave through this one.
import { useMutation, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useId, type Dispatch, type SetStateAction } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { qk, useNodes } from "../../api/hooks";
import { Disclosure } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Button, Field, Pill, Segmented, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { commit, useDraft } from "../../lib/draft";
import { fieldErrors } from "../../lib/fields";
import { destIsIP } from "../../lib/format";
import { exitOf, relayActive, relayDraftOf, relayPatch, relayRoute, type RelayDraft } from "./cascade-model";
import { exitChangeNodes, sameRoute, type ExitRoute, type WarpState } from "./inbound/exit-state";
import { exitLabel } from "./inbound/exit-text";
import { TargetPicker } from "./inbound/target";
import { ExitPicker, ExitWarning, ProbeLine, refreshExits } from "./node-cascade-exit";
import { useWarp } from "./node-warp";

type Cascade = Schemas["CascadeView"];
type Relay = NonNullable<Cascade["relay"]>;
type Node = Schemas["NodeInfo"];

export function RelayBlock({ nodeId, cascade }: { nodeId: number; cascade: UseQueryResult<Cascade> }) {
  const headingId = useId();
  return (
    // Most nodes relay nothing: the skeleton is the height of the folded block.
    <QueryBoundary query={cascade} pending={<Skeleton style={{ height: 48, borderRadius: 16 }} />}>
      {(c) =>
        relayActive(c.relay) ? (
          <section className="border-t border-[var(--hairline)] pt-4" aria-labelledby={headingId}>
            <h3 id={headingId} className="mb-1 text-[13px] font-semibold">
              {t("cascade.transit.title")}
            </h3>
            <RelayForm nodeId={nodeId} c={c} />
          </section>
        ) : (
          <Disclosure title={t("cascade.transit.folded")} sub={t("cascade.transit.foldedSub")}>
            <RelayForm nodeId={nodeId} c={c} />
          </Disclosure>
        )
      }
    </QueryBoundary>
  );
}

/** A save of the relay form: the body, the route it leaves and the draft sent, whose route it takes. */
type RelaySave = { body: Schemas["CascadePatchInputBody"]; before: ExitRoute; sent: RelayDraft };

/** The save of node nodeId's relay form: the draft takes the panel's answer, and the exits the route left and took are read anew. */
function useRelaySave(nodeId: number, setDraft: Dispatch<SetStateAction<RelayDraft>>) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ body }: RelaySave) => unwrap(api.PATCH("/api/v1/nodes/{id}/cascade", { params: { path: { id: nodeId } }, body })),
    onSuccess: (view, { before, sent }) => {
      // The answer is this node's cascade, fresh; the exits it left and took are stale.
      qc.setQueryData(qk.cascade(nodeId), view);
      setDraft(commit(relayDraftOf(view.relay), sent));
      void refreshExits(qc, exitChangeNodes([{ node_id: nodeId, before, after: sent.route }]).filter((id) => id !== nodeId));
      toast.ok(t("cascade.saved"));
    },
  });
}

function RelayForm({ nodeId, c }: { nodeId: number; c: Cascade }) {
  const nodes = useNodes();
  const relay = c.relay;
  // «Проверить» refetches `c`: the chosen route and site survive it.
  const { draft, setDraft } = useDraft<RelayDraft>(relayDraftOf(relay));
  // Asking for WARP asks the node: only for the warning of a route through it.
  const warp = useWarp(nodeId, draft.route.outbound === "warp");
  const set = (part: Partial<RelayDraft>) => setDraft((d) => ({ ...d, ...part }));
  const patch = relayPatch(relay, draft);
  const save = useRelaySave(nodeId, setDraft);
  const fields = fieldErrors(save.error);
  const blocked = !patch.changed || patch.exitMissing || patch.siteMissing || patch.portMissing;
  return (
    <>
      <Sources relay={relay} nodes={nodes.data} />
      {relay ? (
        <>
          <RelayListener relay={relay} />
          <RelayTarget relay={relay} nodeId={nodeId} draft={draft} set={set} fields={fields} />
          <RelayPort relay={relay} draft={draft} set={set} error={fields.port} />
        </>
      ) : null}
      {save.isError && !Object.keys(fields).length ? (
        <div className="banner err mb-4" role="alert">
          {errorText(save.error)}
        </div>
      ) : null}
      <RelayRoute nodeId={nodeId} c={c} draft={draft} set={set} nodes={nodes.data} warp={warp.data} error={fields.exit_node_id} />
      <RelayRules relay={relay} draft={draft} set={set} error={fields.rules} />
      <div className="form-actions">
        <Button variant="primary" loading={save.isPending} disabled={blocked} onClick={() => save.mutate({ body: patch.body, before: relayRoute(relay), sent: draft })}>
          {t("common.save")}
        </Button>
      </div>
    </>
  );
}

/** Who leaves through the relay, and on which port. */
function Sources({ relay, nodes }: { relay: Relay | undefined; nodes: readonly Node[] | undefined }) {
  const list = relay?.sources.map((s) => s.name || exitLabel({ outbound: "node", exit_node_id: s.node_id }, nodes)).join(", ");
  return <p className="mb-3 text-xs text-[var(--ink-500)]">{relay && list ? t("cascade.sources", { list, port: relay.port }) : t("cascade.sourcesNone")}</p>;
}

type DraftProps = { draft: RelayDraft; set: (part: Partial<RelayDraft>) => void };

/** The site the connections of other nodes to the relay look like. */
function RelayTarget({ relay, nodeId, draft, set, fields }: DraftProps & { relay: Relay; nodeId: number; fields: Record<string, string> }) {
  const ip = destIsIP(draft.dest);
  return (
    <>
      <Field label={t("cascade.target.label")} hint={t("cascade.target.hint")}>
        <Segmented
          label={t("cascade.target.label")}
          value={draft.auto ? "auto" : "manual"}
          onChange={(v) => set({ auto: v === "auto" })}
          options={[
            { value: "auto", label: t("cascade.target.auto") },
            { value: "manual", label: t("cascade.target.manual") },
          ]}
        />
      </Field>
      {draft.auto ? (
        <p className="-mt-2 mb-4 text-xs text-[var(--ink-500)]">{relay.auto_sni ? t(`cascade.target.source.${relay.target}`, { site: relay.server_name }) : t("cascade.target.autoNext")}</p>
      ) : (
        <>
          <Field label={t("inbounds.dest")} htmlFor="cascade-dest" hint={ip ? t("inbounds.destHintIP") : t("inbounds.destHint")} error={fields.dest}>
            <input
              id="cascade-dest"
              className="input mono"
              value={draft.dest}
              onChange={(e) => set({ dest: e.target.value })}
              placeholder="www.example.com:443"
              aria-invalid={!!fields.dest}
              spellCheck={false}
              autoComplete="off"
            />
          </Field>
          {ip ? (
            <Field label={t("inbounds.sniLabel")} htmlFor="cascade-sni" hint={t("inbounds.sniHint")} error={fields.server_name}>
              <input
                id="cascade-sni"
                className="input mono"
                value={draft.sni}
                onChange={(e) => set({ sni: e.target.value })}
                placeholder="example.com"
                aria-invalid={!!fields.server_name}
                spellCheck={false}
                autoComplete="off"
              />
            </Field>
          ) : null}
          <TargetPicker dest={draft.dest} sni={draft.sni} nodeId={nodeId} onPick={(dest, sni) => set({ dest, sni })} />
        </>
      )}
    </>
  );
}

/** The TCP port other nodes connect to the relay on. */
function RelayPort({ relay, draft, set, error }: DraftProps & { relay: Relay; error?: string }) {
  return (
    <>
      <Field label={t("cascade.port.label")} hint={t("cascade.port.hint")}>
        <Segmented
          label={t("cascade.port.label")}
          value={draft.autoPort ? "auto" : "manual"}
          onChange={(v) => set({ autoPort: v === "auto" })}
          options={[
            { value: "auto", label: t("cascade.port.auto") },
            { value: "manual", label: t("cascade.port.manual") },
          ]}
        />
      </Field>
      {draft.autoPort ? (
        <p className="-mt-2 mb-4 text-xs text-[var(--ink-500)]">{t(relay.auto_port ? "cascade.port.autoNow" : "cascade.port.autoNext", { port: relay.port })}</p>
      ) : (
        <Field label={t("cascade.port.manualLabel")} htmlFor="cascade-port" hint={t("cascade.port.manualHint")} error={error}>
          <input
            id="cascade-port"
            className="input mono max-w-[160px]"
            inputMode="numeric"
            value={draft.port}
            onChange={(e) => set({ port: e.target.value })}
            placeholder="443"
            aria-invalid={!!error}
            autoComplete="off"
          />
        </Field>
      )}
    </>
  );
}

/** Where the relay sends other nodes' traffic, what keeps it from getting out, and the check of the exit node it uses now. */
function RelayRoute({ nodeId, c, draft, set, nodes, warp, error }: DraftProps & { nodeId: number; c: Cascade; nodes: readonly Node[] | undefined; warp: WarpState | undefined; error?: string }) {
  const saved = relayRoute(c.relay);
  // The check is of the way the relay takes now: under another, unsaved one it would mislead.
  const checked = saved.outbound === "node" && sameRoute(draft.route, saved);
  return (
    <>
      <Field label={t("cascade.route")} hint={t(`cascade.routeHint.${draft.route.outbound}`)} error={error}>
        <ExitPicker value={draft.route} onChange={(route) => set({ route })} nodes={nodes} from={nodeId} label={t("cascade.route")} invalid={!!error} />
        {checked ? <ProbeLine exit={exitOf(c, saved)} loading={false} /> : null}
      </Field>
      <ExitWarning route={draft.route} nodes={nodes} warp={warp} />
    </>
  );
}

/**
 * Whether the node's routing rules take other nodes' traffic before the route above does. Shown
 * before the relay is there too: the save makes it, as for the route. A node too old for it is
 * worth a word only while the switch is on: off, its age changes nothing. The server refuses a
 * switch that would send the traffic round in a loop or through a chain longer than 8 hops,
 * naming the step it is refused at (A → B).
 */
function RelayRules({ relay, draft, set, error }: DraftProps & { relay: Relay | undefined; error?: string }) {
  return (
    <>
      <SwitchRow className="pt-0" label={t("cascade.rules.label")} sub={t("cascade.rules.hint")} checked={draft.rules} onChange={(rules) => set({ rules })} />
      {relay?.rules_outdated && draft.rules ? (
        <p className="mb-3 text-xs text-[var(--honey-600)]" role="status">
          {t("cascade.rules.outdated")}
        </p>
      ) : null}
      {error ? (
        <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
          {error}
        </p>
      ) : null}
    </>
  );
}

// The relay's listener on the node. A port another program holds keeps it from starting,
// and the nodes that leave through it then reach that program instead.
function RelayListener({ relay }: { relay: Relay }) {
  const state = relay.listener;
  if (state === "unknown") return null;
  return (
    <div className="mb-3">
      <Pill tone={state === "ok" ? "ok" : "bad"}>{t(`cascade.listener.${state}`, { port: relay.port })}</Pill>
      {state === "ok" ? null : (
        <div className="banner err mt-2" role="alert">
          <div>
            {t(state === "busy" ? "cascade.listener.busyText" : "cascade.listener.failedText", { port: relay.port })}
            {relay.error ? <div className="mt-1 break-all font-mono text-xs opacity-80">{relay.error}</div> : null}
          </div>
        </div>
      )}
    </div>
  );
}
