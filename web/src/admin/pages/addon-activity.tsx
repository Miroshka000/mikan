// What an addon of v3 did: its changes, what it read and was refused, what it wrote as the bot, where it
// went and what it spent. Names of hosts and details come from the addon: plain text, never a link.
import { Activity as ActivityIcon } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useAddonActivity, useAddonChanges, type AddonInstall } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { Bar, Button, EmptyState, Segmented, Skeleton } from "../../components/ui";
import { ADDON_ERRORS } from "../../gen/addons";
import { t } from "../../i18n";
import { bytes, dateShort, dateTime, num } from "../../lib/format";
import { localized } from "../../lib/localized";
import { meets, pagedItems } from "../../lib/paging";
import { EgressLimitCard } from "./addon-activity-limit";
import { daysOf, failureText, hostsInOrder, hostText, isIdle, messageText, operationText, PERIODS, readTitle, type Activity, type Period } from "./addon-activity-model";
import { amountText, budgetTitle, objectsTitle } from "./addon-install-model";
import { AuditRow } from "./settings/audit";

export function ActivityTab({ view, name }: { view: AddonInstall; name: string }) {
  // The panel shows this to the admin alone.
  const isSupport = useSupportMode() !== undefined;
  if (isSupport) {
    return (
      <Card title={t("addonActivity.title")}>
        <p className="muted">{t("addonActivity.ownerOnly")}</p>
      </Card>
    );
  }
  return <Activities iid={view.iid} name={name} />;
}

function Activities({ iid, name }: { iid: string; name: string }) {
  const [days, setDays] = useState<Period>(7);
  const activity = useAddonActivity(iid, days);
  return (
    <>
      <Segmented
        label={t("addonActivity.period.label")}
        value={String(days)}
        options={PERIODS.map((n) => ({ value: String(n), label: t(`addonActivity.period.${n}`) }))}
        onChange={(v) => setDays(PERIODS.find((n) => String(n) === v) ?? days)}
      />
      <QueryBoundary query={activity} pending={<Skeleton style={{ height: 240, borderRadius: 16 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
        {(a) => (
          <>
            <DaysCard activity={a} />
            <Changes key={days} iid={iid} days={days} first={a.changes} />
            <PeopleCard reads={a.reads} messages={a.messages} />
            <RefusalsCard refusals={a.refusals} all={a.refusals_all} />
            <HostsCard hosts={a.hosts} all={a.hosts_all} />
            <EgressLimitCard iid={iid} name={name} limit={a.egress} />
            <BudgetsCard budgets={a.budgets} />
          </>
        )}
      </QueryBoundary>
    </>
  );
}

type Words = { ru: string; en: string };

/** The contract's words; the code itself for one a later panel brings. */
const refusalText = (code: string): string => localized((ADDON_ERRORS as Record<string, { text: Words } | undefined>)[code]?.text, code);

function DaysCard({ activity }: { activity: Activity }) {
  if (isIdle(activity)) {
    return (
      <section className="card glass">
        <EmptyState icon={ActivityIcon} title={t("addonActivity.empty")} text={t("addonActivity.emptyText")} />
      </section>
    );
  }
  return (
    <Card title={t("addonActivity.days.title")} sub={t("addonActivity.days.sub")}>
      <Table
        none={t("addonActivity.days.none")}
        head={[t("addonActivity.days.date"), t("addonActivity.days.objects"), t("addonActivity.days.messages"), t("addonActivity.days.traffic"), t("addonActivity.days.refused")]}
        rows={daysOf(activity.hours).map((d) => ({ key: d.date, cells: [dateShort(d.at), num(d.objects), num(d.messages), bytes(d.bytes), num(d.refused)] }))}
      />
    </Card>
  );
}

function Changes({ iid, days, first }: { iid: string; days: Period; first: Activity["changes"] }) {
  // The page the older ones go on from: the first one moves as new changes come. Once it has moved past that
  // page whole, those between the two are not here, and the list begins anew.
  const [kept, setStart] = useState<Activity["changes"]>();
  const start = kept && meets(first, kept) ? kept : undefined;
  const more = useAddonChanges(iid, days, start?.next);
  const items = pagedItems([first, ...(start ? [start] : []), ...(more.data?.pages ?? [])]);
  const isMore = start ? more.hasNextPage || more.isError || more.isPending : first.next > 0;
  const load = () => {
    if (!start) setStart(first);
    else void (more.data ? more.fetchNextPage() : more.refetch());
  };
  return (
    <Card title={t("addonActivity.changes.title")} sub={t("addonActivity.changes.sub")}>
      {items.length === 0 ? (
        <p className="muted text-[13px]">{t("addonActivity.changes.none")}</p>
      ) : (
        <ul className="row-list">
          {items.map((e) => (
            <AuditRow key={e.id} e={e} />
          ))}
        </ul>
      )}
      {more.error ? (
        <p role="alert" className="mt-3 text-[13px] text-[var(--berry-600)]">
          {t("addonActivity.changes.failed")}
        </p>
      ) : null}
      {isMore ? (
        <Button className="mt-3" size="sm" loading={more.isFetching} onClick={load}>
          {t("payments.more")}
        </Button>
      ) : null}
    </Card>
  );
}

function PeopleCard({ reads, messages }: Pick<Activity, "reads" | "messages">) {
  return (
    <Card title={t("addonActivity.people.title")} sub={t("addonActivity.people.sub")}>
      <div className="flex flex-col gap-5">
        <Table
          none={t("addonActivity.people.noReads")}
          head={[t("addonActivity.people.scope"), t("addonActivity.people.selector"), t("addonActivity.people.calls"), t("addonActivity.people.objects")]}
          rows={reads.map((r) => ({ key: `${r.scope} ${r.selector ?? ""}`, cells: [readTitle(r.scope), r.selector ? objectsTitle(r.selector) : "", num(r.calls), num(r.objects)] }))}
        />
        <Table
          none={t("addonActivity.messages.none")}
          head={[t("addonActivity.messages.title"), t("addonActivity.count")]}
          rows={messages.map((m) => ({ key: m.kind, cells: [messageText(m.kind), num(m.n)] }))}
        />
      </div>
    </Card>
  );
}

function RefusalsCard({ refusals, all }: { refusals: Activity["refusals"]; all: number }) {
  return (
    <Card title={t("addonActivity.refusals.title")} sub={t("addonActivity.refusals.sub")}>
      <Table
        none={t("addonActivity.refusals.none")}
        head={[t("addonActivity.refusals.why"), t("addonActivity.refusals.operation"), t("addonActivity.count")]}
        rows={refusals.map((r) => ({ key: `${r.code} ${r.operation}`, cells: [refusalText(r.code), <span className="mono text-xs">{operationText(r.operation)}</span>, num(r.calls)] }))}
      />
      {all > refusals.length ? <p className="muted mt-3 text-[13px]">{t("addonActivity.refusals.more", { n: num(all - refusals.length) })}</p> : null}
    </Card>
  );
}

function HostsCard({ hosts, all }: { hosts: Activity["hosts"]; all: number }) {
  return (
    <Card title={t("addonActivity.hosts.title")} sub={t("addonActivity.hosts.sub")}>
      <Table
        none={t("addonActivity.hosts.none")}
        head={[t("addonActivity.hosts.host"), t("addonActivity.hosts.up"), t("addonActivity.hosts.down"), t("addonActivity.hosts.conns"), t("addonActivity.hosts.secrets"), t("addonActivity.hosts.failed")]}
        rows={hostsInOrder(hosts).map((h) => ({
          key: `${h.host}:${h.port}`,
          cells: [
            <bdi className="mono text-xs break-all">{hostText(h)}</bdi>,
            bytes(h.up),
            bytes(h.down),
            num(h.conns),
            num(h.with_secret),
            h.failed > 0 ? `${num(h.failed)}: ${h.failures.map(failureText).join(", ")}` : "0",
          ],
        }))}
      />
      {all > hosts.length ? <p className="muted mt-3 text-[13px]">{t("addonActivity.hosts.more", { n: num(all - hosts.length) })}</p> : null}
    </Card>
  );
}

function BudgetsCard({ budgets }: Pick<Activity, "budgets">) {
  if (budgets.length === 0) return null;
  return (
    <Card title={t("addonActivity.budgets.title")} sub={t("addonActivity.budgets.sub")}>
      <ul className="flex flex-col gap-4 text-[13px]">
        {budgets.map((b) => (
          <li key={`${b.scope} ${b.name}`}>
            <p className="mb-2 flex flex-wrap justify-between gap-x-3">
              <span>
                {readTitle(b.scope)}. {budgetTitle(b.name)}
              </span>
              <span className="num">{t("addonActivity.budgets.used", { used: amountText(String(b.used), b.unit) ?? "", limit: amountText(String(b.limit), b.unit) ?? "" })}</span>
            </p>
            <Bar pct={b.limit > 0 ? Math.min(100, (b.used / b.limit) * 100) : 100} label={budgetTitle(b.name)} />
            <p className="muted mt-1 text-xs">{t("addonActivity.budgets.ends", { when: dateTime(b.ends) })}</p>
          </li>
        ))}
      </ul>
    </Card>
  );
}

function Table({ head, rows, none }: { head: string[]; rows: { key: string; cells: ReactNode[] }[]; none?: string }) {
  if (rows.length === 0) return <p className="muted text-[13px]">{none}</p>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-[13px]">
        <thead className="text-left text-xs text-[var(--ink-500)]">
          <tr>
            {head.map((title) => (
              <th key={title} scope="col" className="py-1.5 pr-3 font-normal">
                {title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="num">
          {rows.map(({ key, cells }) => (
            <tr key={key} className="border-t border-[var(--hairline)] align-top">
              {cells.map((cell, i) => (
                <td key={head[i]} className="py-1.5 pr-3">
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
