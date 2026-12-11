// «Тест маршрута»: a connection followed through a node's rules as the panel has them: which
// stage decided, the rule that took it (a way to its form), where it leaves, every rule looked
// at on the way and the addresses a name gave for the rules by IP. A rule whose geo base the
// panel has not got cannot be checked: it says so. A connection of another node through this
// one (transit) meets only the rules the node runs for it, and one that leaves through another
// node is tested there next, hop by hop along a chain.
import { useMutation, type UseMutationResult } from "@tanstack/react-query";
import { ArrowRight, FlaskConical, Info, TriangleAlert } from "lucide-react";
import { useId, useRef, useState, type FormEvent } from "react";
import { errorText, type Schemas } from "../../../api/client";
import { routingActions, useInbounds, useNodes, useRoutingProfiles, useUsers } from "../../../api/hooks";
import { Select } from "../../../components/select";
import { Button, EmptyState, Field, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { useDebounced } from "../../../lib/debounce";
import { nodeLabel } from "../../../lib/node-label";
import type { RoutingAddress } from "../../search";
import { asTransit, atNode, nextNode, ruleIndex, testBody, type Profile, type TestForm } from "./model";
import { ruleName } from "./text";

type Result = Schemas["RouteTestResult"];
type TestRun = { node: number; body: Schemas["RouteTestInput"] };
type Go = (a: RoutingAddress) => void;
type Whose = "clients" | "transit";

const NEW_TEST: TestForm = { host: "", port: "443", network: "tcp", inbound: 0, user: 0, transit: false };

/** A client by a part of the name: the first matches of the search, and none for a connection without one. */
function ClientPick({ value, onChange }: { value: number; onChange: (id: number) => void }) {
  const id = useId();
  const [q, setQ] = useState("");
  const query = useDebounced(q.trim());
  const users = useUsers({ state: "all", q: query, hidden: "show" }, { limit: 20, refetchInterval: false });
  const list = users.data?.items ?? [];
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

/** The node's protocol the client comes by; any by default. */
function InboundPick({ id, node, value, onChange }: { id: string; node: number; value: number; onChange: (id: number) => void }) {
  const inbounds = useInbounds();
  const own = (inbounds.data ?? []).filter((i) => i.node_id === node);
  return (
    <Field label={t("serverRouting.test.inbound")} htmlFor={`${id}-in`}>
      <Select id={`${id}-in`} className="input" value={String(value)} onChange={(e) => onChange(Number(e.target.value))}>
        <option value="0">{t("serverRouting.test.anyInbound")}</option>
        {own.map((i) => (
          <option key={i.id} value={String(i.id)}>
            {i.name}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** Whose connection the test follows: a client's of the node, or one another node passes through it. */
function WhoseField({ transit, onChange }: { transit: boolean; onChange: (transit: boolean) => void }) {
  const options: { value: Whose; label: string }[] = [
    { value: "clients", label: t("serverRouting.test.clients") },
    { value: "transit", label: t("serverRouting.test.transit") },
  ];
  return (
    <Field label={t("serverRouting.test.whose")} hint={transit ? t("serverRouting.test.transitHint") : undefined}>
      <Segmented<Whose> label={t("serverRouting.test.whose")} value={transit ? "transit" : "clients"} onChange={(v) => onChange(v === "transit")} options={options} />
    </Field>
  );
}

function TestFields({ id, node, onNode, form, set }: { id: string; node: number; onNode: (id: number) => void; form: TestForm; set: (p: Partial<TestForm>) => void }) {
  const nodes = useNodes();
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
      <WhoseField transit={form.transit} onChange={(transit) => set({ transit })} />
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
      {form.transit ? null : (
        <>
          <InboundPick id={id} node={node} value={form.inbound} onChange={(inbound) => set({ inbound })} />
          <ClientPick value={form.user} onChange={(user) => set({ user })} />
        </>
      )}
    </>
  );
}

export function TesterTab({ go }: { go: Go }) {
  const id = useId();
  const nodes = useNodes();
  const [picked, setPicked] = useState<number | null>(null);
  const [form, setForm] = useState(NEW_TEST);
  const test = useMutation({ mutationFn: (v: TestRun) => routingActions.test(v) });
  const node = picked ?? nodes.data?.[0]?.id;
  const body = testBody(form);
  const set = (p: Partial<TestForm>) => {
    // A protocol is its node's own: one picked on the first node of the list pins that node, or
    // the list read in another order would show another node and send this protocol to it.
    if (p.inbound && picked === null && node !== undefined) setPicked(node);
    setForm((f) => ({ ...f, ...p }));
  };
  // A node the admin picks, or the next one a result leads to: the protocol goes back to any.
  const toNode = (n: number, changes?: Partial<TestForm>) => {
    setPicked(n);
    setForm((f) => atNode(f, changes));
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (node !== undefined && body) test.mutate({ node, body });
  };
  // The connection the result is of goes on as transit at the next node, the form showing it.
  const further = (next: number) => {
    const last = test.variables?.body;
    if (!last) return;
    const transit = asTransit(last);
    toNode(next, { host: transit.host, port: String(transit.port), network: transit.network, transit: true });
    test.mutate({ node: next, body: transit });
  };
  if (nodes.data && nodes.data.length === 0) return <section className="card glass"><EmptyState icon={FlaskConical} title={t("nodes.emptyTitle")} text={t("nodes.emptyText")} /></section>;
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,380px)_minmax(0,1fr)]">
      <form className="card glass" onSubmit={submit} noValidate aria-label={t("serverRouting.tabs.test")}>
        <p className="mb-4 text-[13px] text-[var(--ink-600)]">{t("serverRouting.test.intro")}</p>
        {node !== undefined ? <TestFields id={id} node={node} onNode={toNode} form={form} set={set} /> : null}
        <Button type="submit" variant="primary" loading={test.isPending} disabled={!body || node === undefined}>
          <FlaskConical size={16} aria-hidden /> {t("serverRouting.test.run")}
        </Button>
      </form>
      <ResultPanel test={test} go={go} onFurther={further} />
    </div>
  );
}

type PanelProps = { test: UseMutationResult<Result, Error, TestRun>; go: Go; onFurther: (node: number) => void };

/**
 * The last test's answer, its error, or a skeleton while it runs. useMutation keeps the state of
 * the last run alone, so an earlier answer cannot take a later one's place. «Проверить дальше»
 * goes with the answer it is in: the section takes the focus first, or it would fall to the page.
 */
function ResultPanel({ test, go, onFurther }: PanelProps) {
  const profiles = useRoutingProfiles();
  const box = useRef<HTMLElement>(null);
  const further = (node: number) => {
    box.current?.focus({ preventScroll: true });
    onFurther(node);
  };
  return (
    <section ref={box} tabIndex={-1} className="card glass min-w-0" aria-live="polite" aria-busy={test.isPending}>
      {test.isPending ? (
        <div className="flex flex-col gap-3" role="status" aria-label={t("common.loading")}>
          <Skeleton style={{ width: "40%" }} />
          <Skeleton style={{ width: "60%", height: 20 }} />
          <Skeleton style={{ height: 120, borderRadius: 12 }} />
        </div>
      ) : test.error ? (
        <p className="banner err" role="alert">
          {errorText(test.error)}
        </p>
      ) : test.data ? (
        <TestResult r={test.data} transit={test.variables?.body.transit === true} profiles={profiles.data ?? []} go={go} onFurther={further} />
      ) : (
        <p className="text-[13px] text-[var(--ink-500)]">{t("serverRouting.test.empty")}</p>
      )}
    </section>
  );
}

type ResultProps = { r: Result; transit: boolean; profiles: Profile[]; go: Go; onFurther: (node: number) => void };

/**
 * The stage that decided, where the connection leaves, the rule that took it and the way to its
 * form, and the test at the node it leaves through. Transit meets WARP by WARP's routes alone.
 */
function Verdict({ r, transit, profiles, go, onFurther }: ResultProps) {
  const at = r.rule_id ? ruleIndex(profiles).get(r.rule_id) : undefined;
  const next = nextNode(r);
  return (
    <>
      <p className="text-[13px] text-[var(--ink-500)]">{transit && r.stage === "warp" ? t("serverRouting.test.transitWarp") : t(`serverRouting.test.stage.${r.stage}`)}</p>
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
      {next !== undefined ? (
        <div className="mt-3">
          <Button size="sm" onClick={() => onFurther(next)}>
            <FlaskConical size={14} aria-hidden /> {t("serverRouting.test.further", { name: r.target.name })}
          </Button>
        </div>
      ) : null}
    </>
  );
}

/** Why a test of transit looked at no rule: the relay does not take the node's rules, or the node's release does not know them. */
function TransitNote({ r }: { r: Result }) {
  if (!r.relay_rules) {
    return (
      <p className="banner" role="status">
        <Info size={16} className="shrink-0" aria-hidden /> {t("serverRouting.test.rulesOff")}
      </p>
    );
  }
  if (!r.rules_outdated) return null;
  return (
    <p className="banner warn" role="status">
      <TriangleAlert size={16} className="shrink-0" aria-hidden /> {t("serverRouting.test.rulesOutdated")}
    </p>
  );
}

function TestResult(p: ResultProps) {
  const { r, transit, profiles } = p;
  const rules = ruleIndex(profiles);
  const unknown = r.trace.some((s) => s.result === "unknown_geo");
  return (
    <div className="flex flex-col gap-3">
      <Verdict {...p} />
      {r.resolved?.length ? <p className="text-xs text-[var(--ink-600)]">{t("serverRouting.test.resolved", { list: r.resolved.join(", ") })}</p> : null}
      {transit ? <TransitNote r={r} /> : null}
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
