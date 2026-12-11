// The inspector of a route: a protocol's or a node transit's way out, with a select for it (the
// keyboard's and the phone's way to change it), the server's word on the draft, the probe, the
// port and the site the traffic looks like, whether the node's rules take the transit first,
// the IP version of the cascade links, and the ways to the protocol's form and to «Выход и
// каскад».
import { Pencil, Undo2, Waypoints } from "lucide-react";
import { useId } from "react";
import type { Inbound, Schemas } from "../../../api/client";
import { Select } from "../../../components/select";
import { Button, Field, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { ago, maskedAs } from "../../../lib/format";
import { nodeLabel } from "../../../lib/node-label";
import { exitLabel } from "../inbound/exit-text";
import { hostPort } from "../inbound/shared";
import { CASCADE_IP_VERSIONS, cascadeIPVersion } from "../nodes/ipv6-fields";
import { connectIssue, ipKey, parseRouteValue, routeOf, routeValue, savedIPVersion, type Draft, type Graph, type Route, type Source, type TransitRules } from "./model";
import { Fact, OutcomeNote, PanelHead, type InspectorCtx } from "./parts";
import { noteOf, probeOf, probeText } from "./view";

type Node = Schemas["NodeInfo"];
type Relay = NonNullable<Schemas["CascadeView"]["relay"]>;

/** The ways out a select offers a source: straight out, WARP, every other node; one the server would refuse is there but disabled, with why. */
function routeOptions(g: Graph, d: Draft, transit: TransitRules, s: Source): { value: string; label: string; disabled: boolean }[] {
  const out = [
    { value: "direct", label: t("inbounds.outboundDirect"), disabled: false },
    { value: "warp", label: "WARP", disabled: false },
  ];
  for (const n of g.servers) {
    if (n.id === s.node) continue;
    const r: Route = { outbound: "node", exit_node_id: n.id };
    const issue = connectIssue(g, d, transit, s, r);
    out.push({ value: routeValue(r), label: issue ? `${nodeLabel(n)} · ${t(`topology.issue.${issue}`)}` : nodeLabel(n), disabled: !!issue });
  }
  // A route to a node that is gone still shows as what is set now.
  const now = routeOf(d, s);
  if (!out.some((o) => o.value === routeValue(now))) out.push({ value: routeValue(now), label: exitLabel(now, g.servers), disabled: true });
  return out;
}

function RouteField({ s, ctx }: { s: Source; ctx: InspectorCtx }) {
  const id = useId();
  return (
    <Field label={t("inbounds.outbound")} htmlFor={id}>
      <Select
        id={id}
        className="input"
        value={routeValue(routeOf(ctx.draft, s))}
        disabled={ctx.busy}
        onChange={(e) => {
          const next = parseRouteValue(e.target.value);
          if (next) ctx.onRoute(s.key, next);
        }}
      >
        {routeOptions(ctx.graph, ctx.draft, ctx.transit, s).map((o) => (
          <option key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** What the server would say, what happens to the traffic, and the draft's own state for this route. */
function RouteNotes({ s, ctx }: { s: Source; ctx: InspectorCtx }) {
  const note = noteOf(ctx.graph, ctx.draft, s, ctx.verdicts.get(s.key));
  return (
    <>
      {note.text ? (
        <p className={note.bad ? "topo-note is-bad" : "topo-note is-warn"} role={note.bad ? "alert" : "status"}>
          {note.text}
        </p>
      ) : null}
      <OutcomeNote outcome={ctx.outcome} change={s.key} />
      {ctx.draft.routes.has(s.key) ? (
        <div className="topo-drafted">
          <span>{t("topology.inspector.drafted")}</span>
          <Button size="sm" variant="ghost" disabled={ctx.busy} onClick={() => ctx.onRoute(s.key, s.saved)}>
            <Undo2 size={16} aria-hidden /> {t("topology.inspector.revert")}
          </Button>
        </div>
      ) : null}
    </>
  );
}

/** The last probe of a saved route to another node: what sites see, where, and when it was looked. */
function ProbeFact({ s, ctx }: { s: Source; ctx: InspectorCtx }) {
  const r = routeOf(ctx.draft, s);
  if (r.outbound !== "node") return null;
  if (ctx.draft.routes.has(s.key)) return <Fact term={t("topology.inspector.probe")}>{t("topology.probe.later")}</Fact>;
  const p = probeOf(ctx.graph, s, r);
  if (!p) return <Fact term={t("topology.inspector.probe")}>{t("cascade.unknown")}</Fact>;
  const extra = [p.colo ? t("topology.probe.colo", { colo: p.colo }) : "", t("topology.probe.checked", { ago: ago(p.checked_at) })].filter(Boolean).join(" · ");
  return (
    <Fact term={t("topology.inspector.probe")}>
      <span className={p.ok ? undefined : "text-[var(--berry-600)]"}>{probeText(p)}</span>
      <span className="block text-xs text-[var(--ink-500)]">{extra}</span>
    </Fact>
  );
}

function InboundFacts({ i, n }: { i: Inbound; n: Node | undefined }) {
  // Behind the node's shared 443 clients come to 443; the protocol's own port is an inner one.
  const port = i.sni443 && n?.sni_router ? t("inbounds.portShared", { port: i.port }) : t("inbounds.port", { port: i.listen ? hostPort(i.listen, i.port) : i.port, network: i.network });
  return (
    <>
      <Fact term={t("topology.inspector.port")}>{port}</Fact>
      {i.dest ? <Fact term={t("topology.inspector.masking")}>{maskedAs(i)}</Fact> : null}
    </>
  );
}

/**
 * Whether the node's routing rules take the transit before its route does: the loops and the
 * chains the map judges go by them too. A node too old for them sends all of it by the route.
 */
function RulesFact({ relay }: { relay: Relay }) {
  return (
    <Fact term={t("cascade.rules.label")}>
      {t(relay.rules ? "cascade.rules.on" : "cascade.rules.off")}
      {relay.rules && relay.rules_outdated ? <span className="block text-xs text-[var(--honey-600)]">{t("cascade.rules.outdated")}</span> : null}
    </Fact>
  );
}

/** The transit of a node: who passes traffic through it, the entrance they reach, the site it looks like and whether the node's rules take it first. */
function RelayFacts({ node, ctx }: { node: number; ctx: InspectorCtx }) {
  const relay = ctx.graph.cascades.get(node)?.relay;
  const rules = relay ? <RulesFact relay={relay} /> : null;
  if (!relay?.sources.length) {
    return (
      <>
        <Fact term={t("topology.server.relay")}>{t("topology.inspector.dormant")}</Fact>
        {rules}
      </>
    );
  }
  const name = (id: number, given: string) => {
    const n = ctx.graph.server.get(id);
    return given || (n ? nodeLabel(n) : `#${id}`);
  };
  return (
    <>
      <Fact term={t("topology.server.relay")}>{t("cascade.sources", { list: relay.sources.map((x) => name(x.node_id, x.name)).join(", "), port: relay.port })}</Fact>
      {relay.listener !== "unknown" ? (
        <Fact term={t("topology.inspector.listener")}>
          <Pill tone={relay.listener === "ok" ? "ok" : "bad"}>{t(`cascade.listener.${relay.listener}`, { port: relay.port })}</Pill>
        </Fact>
      ) : null}
      {relay.server_name ? <Fact term={t("topology.inspector.masking")}>{relay.server_name}</Fact> : null}
      {rules}
    </>
  );
}

/** The IP version of the node's links to the next nodes, one for all of them. */
function IPVersionField({ node, ctx }: { node: number; ctx: InspectorCtx }) {
  const id = useId();
  const saved = savedIPVersion(ctx.graph, node);
  if (saved === undefined) {
    return cascadeIPVersion(ctx.graph.cascades.get(node)).mixed ? <p className="muted text-xs">{t("topology.ipVersion.mixed")}</p> : null;
  }
  return (
    <>
      <Field label={t("topology.ipVersion.label")} htmlFor={id} hint={t("topology.ipVersion.hint")}>
        <Select
          id={id}
          className="input"
          value={ctx.draft.ip.get(node) ?? saved}
          disabled={ctx.busy}
          onChange={(e) => {
            const v = CASCADE_IP_VERSIONS.find((x) => x === e.target.value);
            if (v) ctx.onIPVersion(node, v);
          }}
        >
          {CASCADE_IP_VERSIONS.map((v) => (
            <option key={v} value={v}>
              {t(`topology.ipVersion.${v}`)}
            </option>
          ))}
        </Select>
      </Field>
      <OutcomeNote outcome={ctx.outcome} change={ipKey(node)} />
    </>
  );
}

/** The protocol's kind as its card on the servers page says it. */
const kindOf = (i: Inbound) => (i.preset === "custom" ? t("inbounds.customOf", { type: i.type }) : i.title);

function RouteActions({ s, n, ctx }: { s: Source; n: Node; ctx: InspectorCtx }) {
  const i = s.inbound;
  return (
    <div className="topo-actions">
      {i ? (
        <Button size="sm" onClick={() => ctx.actions.onEditInbound(i)}>
          <Pencil size={16} aria-hidden /> {t("inbounds.configure")}
        </Button>
      ) : null}
      <Button size="sm" onClick={() => ctx.actions.onCascade(n, i?.id)}>
        <Waypoints size={16} aria-hidden /> {t("cascade.title")}
      </Button>
    </div>
  );
}

export function SourcePanel({ s, ctx, headingId }: { s: Source; ctx: InspectorCtx; headingId: string }) {
  const n = ctx.graph.server.get(s.node);
  const label = n ? nodeLabel(n) : "";
  return (
    <>
      <PanelHead id={headingId} title={s.inbound ? s.inbound.name : t("topology.server.relay")} sub={s.inbound ? `${label} · ${kindOf(s.inbound)}` : label} />
      <RouteField s={s} ctx={ctx} />
      <RouteNotes s={s} ctx={ctx} />
      <dl className="topo-facts">
        <ProbeFact s={s} ctx={ctx} />
        {s.inbound ? <InboundFacts i={s.inbound} n={n} /> : <RelayFacts node={s.node} ctx={ctx} />}
      </dl>
      {routeOf(ctx.draft, s).outbound === "node" ? <IPVersionField node={s.node} ctx={ctx} /> : null}
      {n ? <RouteActions s={s} n={n} ctx={ctx} /> : null}
    </>
  );
}
