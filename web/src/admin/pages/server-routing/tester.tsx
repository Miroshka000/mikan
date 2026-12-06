// «Тест маршрута»: a connection followed through a node's rules as the panel has them: which
// stage decided, the rule that took it (a way to its form), where it leaves, every rule looked
// at on the way and the addresses a name gave for the rules by IP. A rule whose geo base the
// panel has not got cannot be checked: it says so.
import { useMutation } from "@tanstack/react-query";
import { ArrowRight, FlaskConical, Info } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { errorText, type Schemas } from "../../../api/client";
import { routingActions, useInbounds, useNodes, useRoutingProfiles, useUsersPages } from "../../../api/hooks";
import { Select } from "../../../components/select";
import { Button, EmptyState, Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { useDebounced } from "../../../lib/debounce";
import { nodeLabel } from "../../../lib/node-label";
import type { RoutingAddress } from "../../search";
import { ruleIndex, testBody, type Profile, type TestForm } from "./model";
import { ruleName } from "./rules";

type Result = Schemas["RouteTestResult"];
type Go = (a: RoutingAddress) => void;

const NEW_TEST: TestForm = { host: "", port: "443", network: "tcp", inbound: 0, user: 0 };

/** A client by a part of the name: the first matches of the search, and none for a connection without one. */
function ClientPick({ value, onChange }: { value: number; onChange: (id: number) => void }) {
  const id = useId();
  const [q, setQ] = useState("");
  const query = useDebounced(q.trim());
  const users = useUsersPages({ state: "all", q: query, hidden: "show" }, { limit: 20, poll: false });
  const list = users.data?.pages.flatMap((p) => p.items) ?? [];
  return (
    <Field label={t("serverRouting.test.client")} htmlFor={`${id}-q`} hint={t("serverRouting.test.clientHint")}>
      <input id={`${id}-q`} className="input" type="search" value={q} placeholder={t("filters.rules.search")} onChange={(e) => setQ(e.target.value)} />
      <Select className="input mt-2" value={String(value)} aria-label={t("serverRouting.test.client")} onChange={(e) => onChange(Number(e.target.value))}>
        <option value="0">{t("serverRouting.test.noClient")}</option>
        {value && !list.some((u) => u.id === value) ? <option value={String(value)}>#{value}</option> : null}
        {list.map((u) => (
          <option key={u.id} value={String(u.id)}>
            {u.name} · #{u.id}
          </option>
        ))}
      </Select>
    </Field>
  );
}

function TestFields({ id, node, onNode, form, set }: { id: string; node: number; onNode: (id: number) => void; form: TestForm; set: (p: Partial<TestForm>) => void }) {
  const nodes = useNodes();
  const inbounds = useInbounds();
  const own = (inbounds.data ?? []).filter((i) => i.node_id === node);
  return (
    <>
      <Field label={t("serverRouting.test.node")} htmlFor={`${id}-node`}>
        <Select id={`${id}-node`} className="input" value={String(node)} onChange={(e) => onNode(Number(e.target.value))}>
          {(nodes.data ?? []).map((n) => (
            <option key={n.id} value={String(n.id)}>
              {nodeLabel(n)}
            </option>
          ))}
        </Select>
      </Field>
      <div className="grid grid-cols-[minmax(0,1fr)_96px] gap-3">
        <Field label={t("serverRouting.test.host")} htmlFor={`${id}-host`}>
          <input id={`${id}-host`} className="input mono" value={form.host} placeholder="youtube.com" spellCheck={false} autoCapitalize="off" autoComplete="off" maxLength={253} onChange={(e) => set({ host: e.target.value })} />
        </Field>
        <Field label={t("serverRouting.test.port")} htmlFor={`${id}-port`}>
          <input id={`${id}-port`} className="input" inputMode="numeric" value={form.port} maxLength={5} onChange={(e) => set({ port: e.target.value })} />
        </Field>
      </div>
      <Field label={t("serverRouting.rule.network")}>
        <Segmented<"tcp" | "udp"> label={t("serverRouting.rule.network")} value={form.network} onChange={(v) => set({ network: v })} options={[{ value: "tcp", label: "TCP" }, { value: "udp", label: "UDP" }]} />
      </Field>
      <Field label={t("serverRouting.test.inbound")} htmlFor={`${id}-in`}>
        <Select id={`${id}-in`} className="input" value={String(form.inbound)} onChange={(e) => set({ inbound: Number(e.target.value) })}>
          <option value="0">{t("serverRouting.test.anyInbound")}</option>
          {own.map((i) => (
            <option key={i.id} value={String(i.id)}>
              {i.name}
            </option>
          ))}
        </Select>
      </Field>
      <ClientPick value={form.user} onChange={(user) => set({ user })} />
    </>
  );
}

export function TesterTab({ go }: { go: Go }) {
  const id = useId();
  const nodes = useNodes();
  const profiles = useRoutingProfiles();
  const [picked, setPicked] = useState<number | null>(null);
  const [form, setForm] = useState(NEW_TEST);
  const test = useMutation({ mutationFn: (v: { node: number; body: Schemas["RouteTestInput"] }) => routingActions.test(v) });
  const node = picked ?? nodes.data?.[0]?.id;
  const body = testBody(form);
  const set = (p: Partial<TestForm>) => setForm((f) => ({ ...f, ...p }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (node !== undefined && body) test.mutate({ node, body });
  };
  if (nodes.data && nodes.data.length === 0) return <section className="card glass"><EmptyState icon={FlaskConical} title={t("nodes.emptyTitle")} text={t("nodes.emptyText")} /></section>;
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,380px)_minmax(0,1fr)]">
      <form className="card glass" onSubmit={submit} noValidate aria-label={t("serverRouting.tabs.test")}>
        <p className="mb-4 text-[13px] text-[var(--ink-600)]">{t("serverRouting.test.intro")}</p>
        {node !== undefined ? <TestFields id={id} node={node} onNode={(n) => { setPicked(n); set({ inbound: 0 }); }} form={form} set={set} /> : null}
        <Button type="submit" variant="primary" loading={test.isPending} disabled={!body || node === undefined}>
          <FlaskConical size={16} aria-hidden /> {t("serverRouting.test.run")}
        </Button>
      </form>
      <section className="card glass min-w-0" aria-live="polite">
        {test.error ? <p className="banner err" role="alert">{errorText(test.error)}</p> : null}
        {test.data ? <TestResult r={test.data} profiles={profiles.data ?? []} go={go} /> : test.error ? null : <p className="text-[13px] text-[var(--ink-500)]">{t("serverRouting.test.empty")}</p>}
      </section>
    </div>
  );
}

/** The stage that decided, where the connection leaves, the rule that took it and the way to its form. */
function Verdict({ r, profiles, go }: { r: Result; profiles: Profile[]; go: Go }) {
  const at = r.rule_id ? ruleIndex(profiles).get(r.rule_id) : undefined;
  return (
    <>
      <p className="text-[13px] text-[var(--ink-500)]">{t(`serverRouting.test.stage.${r.stage}`)}</p>
      <p className="mt-1 flex flex-wrap items-center gap-2 text-[16px] font-semibold">
        <ArrowRight size={18} aria-hidden /> {r.target.name}
        <span className="mono text-xs font-normal text-[var(--ink-500)]">{r.outbound}</span>
      </p>
      {r.rule_id ? (
        <p className="mt-2 flex flex-wrap items-center gap-2 text-[13px]">
          <span>{at ? t("serverRouting.test.byRule", { profile: at.profile.name, rule: ruleName(at.rule, at.place) }) : t("serverRouting.gone", { id: r.rule_id })}</span>
          {at ? (
            <button type="button" className="link-btn" onClick={() => go({ profile: at.profile.id, rule: at.rule.id })}>
              {t("serverRouting.test.openRule")}
            </button>
          ) : null}
        </p>
      ) : null}
    </>
  );
}

function TestResult({ r, profiles, go }: { r: Result; profiles: Profile[]; go: Go }) {
  const rules = ruleIndex(profiles);
  const unknown = r.trace.some((s) => s.result === "unknown_geo");
  return (
    <div className="flex flex-col gap-3">
      <Verdict r={r} profiles={profiles} go={go} />
      {r.resolved?.length ? <p className="text-xs text-[var(--ink-600)]">{t("serverRouting.test.resolved", { list: r.resolved.join(", ") })}</p> : null}
      {unknown ? (
        <p className="banner warn" role="status">
          <Info size={16} className="shrink-0" aria-hidden /> {t("serverRouting.test.unknownGeo")}
        </p>
      ) : null}
      {r.trace.length ? (
        <div>
          <h3 className="mb-1 text-[13px] font-semibold">{t("serverRouting.test.trace")}</h3>
          <ol className="rt-trace">
            {r.trace.map((s) => {
              const at = rules.get(s.rule_id);
              return (
                <li key={`${s.profile_id}-${s.rule_id}`} data-result={s.result}>
                  <span className="min-w-0 flex-1 truncate">{at ? `${at.profile.name} / ${ruleName(at.rule, at.place)}` : t("serverRouting.gone", { id: s.rule_id })}</span>
                  <span className="rt-trace-result">{t(`serverRouting.test.step.${s.result}`)}</span>
                </li>
              );
            })}
          </ol>
        </div>
      ) : null}
    </div>
  );
}
