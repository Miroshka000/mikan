// The inspector of the server's routing on the canvas: a rule with its conditions and a select
// of its way out (the keyboard's and the phone's way to change it, the ones the server would
// refuse there but disabled, with why), a profile with its rules, a group, an external proxy
// and a way out of a rule's node with the rules that go there; each with the way to its place
// in the «Роутинг» view.
import "../server-routing/routing.css";
import { ListOrdered, Pencil, Server, Undo2 } from "lucide-react";
import { useId } from "react";
import { Select } from "../../../components/select";
import { Button, Field, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { parseTarget, ruleTarget, sameTarget, targetValue, type Group, type Outbound, type Profile, type Rule, type Target } from "../server-routing/model";
import { RuleChips } from "../server-routing/parts";
import { extAddress, membersText, nodeName, ruleLabel, ruleName, targetLabel } from "../server-routing/text";
import { Fact, NoteIcon, OutcomeNote, PanelHead, type InspectorCtx } from "./parts";
import { ruleIssue, ruleKey, ruleTargetOf, runsOn, WAYS, type Layer, type RoutingId, type Way } from "./routing";
import { issueWord, ruleNote, ruleTone, wayLabel } from "./routing-view";
import { TONE_COLOR } from "./view";

/** The nodes a profile runs on, by name. */
const runsText = (p: Profile, ctx: InspectorCtx) => {
  const on = runsOn(p);
  return on.length ? on.map((id) => nodeName(ctx.names.nodes, id)).join(", ") : t("serverRouting.profiles.noNodes");
};

/** A rule as a button that picks its link: its name or conditions (its profile's too among others'), where it goes, its state as a dot and in words. */
function RulePick({ rule, profile, ctx }: { rule: Rule; profile?: Profile; ctx: InspectorCtx }) {
  const v = ctx.ruleVerdicts.get(rule.id);
  const changed = ctx.rules.has(rule.id);
  const exit = targetLabel(ruleTargetOf(ctx.rules, rule), ctx.names);
  const note = ruleNote(v, exit);
  const label = ruleLabel(rule, ctx.names);
  return (
    <button type="button" className="topo-pick" onClick={() => ctx.select({ kind: "rule", id: rule.id })}>
      <span className="topo-pick-dot" style={{ background: TONE_COLOR[ruleTone(rule, changed, v)] }} aria-hidden />
      <span className="min-w-0 flex-1 truncate">
        {profile ? `${profile.name} / ${label}` : label} → {exit}
        {rule.enabled ? "" : ` · ${t("topology.routing.offShort")}`}
      </span>
      <NoteIcon text={note.text} bad={note.bad} />
    </button>
  );
}

function RulePicks({ title, list, ctx, empty }: { title: string; list: { rule: Rule; profile?: Profile }[]; ctx: InspectorCtx; empty: string }) {
  return (
    <div>
      <h3 className="topo-list-title">{title}</h3>
      {list.length === 0 ? (
        <p className="topo-hint">{empty}</p>
      ) : (
        <ul className="topo-list">
          {list.map(({ rule, profile }) => (
            <li key={rule.id}>
              <RulePick rule={rule} profile={profile} ctx={ctx} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** The rules that send traffic to `target` under the draft. */
const rulesTo = (layer: Layer, ctx: InspectorCtx, target: Target) => [...layer.rule.values()].filter(({ rule }) => sameTarget(ruleTargetOf(ctx.rules, rule), target));

/** The rules that go to a server, a group, a proxy or a way out, for the panel of its card. */
export function RulesTo({ target, ctx }: { target: Target; ctx: InspectorCtx }) {
  if (!ctx.layer) return null;
  const list = rulesTo(ctx.layer, ctx, target);
  if (list.length === 0 && target.kind === "node") return null;
  return <RulePicks title={t("topology.routing.rulesTo")} list={list} ctx={ctx} empty={t("topology.routing.noRulesTo")} />;
}

/**
 * The ways out a select offers a rule, by group; one the server would refuse is there but
 * disabled, with why. A function, not a component: the select reads its options from its
 * children as they are written.
 */
function targetOptions(layer: Layer, profile: Profile, ctx: InspectorCtx) {
  const option = (to: Target, label: string) => {
    const issue = ruleIssue(ctx.graph, ctx.draft, layer, profile, to);
    return (
      <option key={targetValue(to)} value={targetValue(to)} disabled={!!issue}>
        {issue ? `${label} · ${issueWord(issue)}` : label}
      </option>
    );
  };
  return (
    <>
      <optgroup label={t("serverRouting.target.own")}>{WAYS.map((w) => option({ kind: w }, wayLabel(w)))}</optgroup>
      <optgroup label={t("serverRouting.target.nodes")}>{ctx.graph.servers.map((n) => option({ kind: "node", id: n.id }, nodeLabel(n)))}</optgroup>
      {layer.groups.length ? <optgroup label={t("serverRouting.target.groups")}>{layer.groups.map((g) => option({ kind: "group", id: g.id }, g.name))}</optgroup> : null}
      {layer.outbounds.length ? <optgroup label={t("serverRouting.target.outbounds")}>{layer.outbounds.map((o) => option({ kind: "ext", id: o.id }, o.name))}</optgroup> : null}
    </>
  );
}

function TargetField({ layer, rule, profile, ctx }: { layer: Layer; rule: Rule; profile: Profile; ctx: InspectorCtx }) {
  const id = useId();
  const now = ruleTargetOf(ctx.rules, rule);
  return (
    <Field label={t("serverRouting.target.label")} htmlFor={id}>
      <Select
        id={id}
        className="input"
        value={targetValue(now)}
        disabled={ctx.busy}
        onChange={(e) => {
          const next = parseTarget(e.target.value);
          if (next) ctx.onRuleTarget(rule.id, next);
        }}
      >
        {targetOptions(layer, profile, ctx)}
      </Select>
    </Field>
  );
}

/** What the server would say to the rule, its last apply, and the way back to the saved way out. */
function RuleNotes({ rule, ctx }: { rule: Rule; ctx: InspectorCtx }) {
  const note = ruleNote(ctx.ruleVerdicts.get(rule.id), targetLabel(ruleTargetOf(ctx.rules, rule), ctx.names));
  return (
    <>
      {note.text ? (
        <p className={note.bad ? "topo-note is-bad" : "topo-note is-warn"} role={note.bad ? "alert" : "status"}>
          {note.text}
        </p>
      ) : null}
      <OutcomeNote outcome={ctx.outcome} change={ruleKey(rule.id)} />
      {ctx.rules.has(rule.id) ? (
        <div className="topo-drafted">
          <span>{t("topology.inspector.drafted")}</span>
          <Button size="sm" variant="ghost" disabled={ctx.busy} onClick={() => ctx.onRuleTarget(rule.id, ruleTarget(rule))}>
            <Undo2 size={16} aria-hidden /> {t("topology.inspector.revert")}
          </Button>
        </div>
      ) : null}
    </>
  );
}

export function RulePanel({ id, ctx, headingId }: { id: number; ctx: InspectorCtx; headingId: string }) {
  const at = ctx.layer?.rule.get(id);
  if (!ctx.layer || !at) return <PanelHead id={headingId} title={t("topology.inspector.label")} />;
  const { rule, profile, place } = at;
  return (
    <>
      <PanelHead id={headingId} title={ruleName(rule, place)} sub={t("topology.routing.inProfile", { profile: profile.name })} aside={rule.enabled ? undefined : <Pill tone="off">{t("topology.routing.offShort")}</Pill>} />
      <RuleChips match={rule.match} names={ctx.names} shown={4} />
      <TargetField layer={ctx.layer} rule={rule} profile={profile} ctx={ctx} />
      <RuleNotes rule={rule} ctx={ctx} />
      <dl className="topo-facts">
        <Fact term={t("topology.routing.runsOn")}>{runsText(profile, ctx)}</Fact>
      </dl>
      <div className="topo-actions">
        <Button size="sm" onClick={() => ctx.actions.onRouting({ profile: profile.id, rule: rule.id })}>
          <Pencil size={16} aria-hidden /> {t("topology.routing.openRule")}
        </Button>
        <Button size="sm" onClick={() => ctx.actions.onRouting({ profile: profile.id })}>
          <ListOrdered size={16} aria-hidden /> {t("topology.routing.openProfile")}
        </Button>
      </div>
    </>
  );
}

function ProfilePanel({ p, ctx, headingId }: { p: Profile; ctx: InspectorCtx; headingId: string }) {
  return (
    <>
      <PanelHead id={headingId} title={p.name} sub={p.description || undefined} />
      <dl className="topo-facts">
        <Fact term={t("topology.routing.runsOn")}>{runsText(p, ctx)}</Fact>
      </dl>
      <RulePicks title={t("serverRouting.rules.list")} list={p.rules.map((rule) => ({ rule }))} ctx={ctx} empty={t("topology.routing.noRules")} />
      <div className="topo-actions">
        <Button size="sm" onClick={() => ctx.actions.onRouting({ profile: p.id })}>
          <ListOrdered size={16} aria-hidden /> {t("topology.routing.openProfile")}
        </Button>
        <Button size="sm" onClick={() => ctx.actions.onRouting({ rtab: "nodes" })}>
          <Server size={16} aria-hidden /> {t("serverRouting.profiles.assign")}
        </Button>
      </div>
    </>
  );
}

/** A group, a proxy or a way out: its facts, the rules that go there, the way to its tab. */
function TargetPanel({ target, title, sub, facts, ctx, headingId }: { target: Target; title: string; sub?: string; facts?: [string, string][]; ctx: InspectorCtx; headingId: string }) {
  const tab = target.kind === "group" ? "groups" : target.kind === "ext" ? "outbounds" : null;
  return (
    <>
      <PanelHead id={headingId} title={title} sub={sub} />
      {facts?.length ? (
        <dl className="topo-facts">
          {facts.map(([term, value]) => (
            <Fact key={term} term={term}>
              {value}
            </Fact>
          ))}
        </dl>
      ) : null}
      <RulesTo target={target} ctx={ctx} />
      {tab ? (
        <div className="topo-actions">
          <Button size="sm" onClick={() => ctx.actions.onRouting({ rtab: tab })}>
            <Pencil size={16} aria-hidden /> {t(`serverRouting.tabs.${tab}`)}
          </Button>
        </div>
      ) : null}
    </>
  );
}

const onOff = (on: boolean) => (on ? t("topology.routing.on") : t("topology.routing.offFull"));

type PanelProps = { ctx: InspectorCtx; headingId: string };

function GroupPanel({ g, ctx, headingId }: PanelProps & { g: Group }) {
  const facts: [string, string][] = [
    [t("serverRouting.groups.strategyLabel"), t(`serverRouting.groups.strategy.${g.strategy}`)],
    [t("serverRouting.groups.members"), membersText(g, ctx.names) || t("serverRouting.groups.noMembers")],
    [t("topology.routing.state"), onOff(g.enabled)],
  ];
  return <TargetPanel target={{ kind: "group", id: g.id }} title={g.name} sub={`GRP-${g.id}`} facts={facts} ctx={ctx} headingId={headingId} />;
}

function ExtPanel({ o, ctx, headingId }: PanelProps & { o: Outbound }) {
  const facts: [string, string][] = [
    [t("serverRouting.outbounds.server"), extAddress(o)],
    [t("topology.routing.state"), onOff(o.enabled)],
  ];
  return <TargetPanel target={{ kind: "ext", id: o.id }} title={o.name} sub={`EXT-${o.id} · ${t(`serverRouting.outbounds.type.${o.type}`)}`} facts={facts} ctx={ctx} headingId={headingId} />;
}

function WayPanel({ way, ctx, headingId }: PanelProps & { way: Way }) {
  return <TargetPanel target={{ kind: way }} title={wayLabel(way)} sub={t("topology.routing.waySub")} facts={[[t("topology.routing.what"), t(`topology.routing.wayWhat.${way}`)]]} ctx={ctx} headingId={headingId} />;
}

/** The panel of a routing card the canvas picked; null when the card is gone. */
export function RoutingPanel({ at, ctx, headingId }: PanelProps & { at: RoutingId }) {
  const layer = ctx.layer;
  if (!layer) return null;
  if (at.kind === "way") return <WayPanel way={at.way} ctx={ctx} headingId={headingId} />;
  const p = at.kind === "profile" ? layer.profiles.find((x) => x.id === at.id) : undefined;
  if (p) return <ProfilePanel p={p} ctx={ctx} headingId={headingId} />;
  const g = at.kind === "group" ? layer.group.get(at.id) : undefined;
  if (g) return <GroupPanel g={g} ctx={ctx} headingId={headingId} />;
  const o = at.kind === "ext" ? layer.outbound.get(at.id) : undefined;
  return o ? <ExtPanel o={o} ctx={ctx} headingId={headingId} /> : null;
}
