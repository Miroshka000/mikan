// How an installed addon of v3 does: why it does not work, how the server's last start of it went, and
// what the panel knows of its process. The addon's own words are plain text in a direction of their own.
import type { ReactNode } from "react";
import type { Schemas } from "../../api/client";
import type { AddonInstall } from "../../api/hooks";
import { Card } from "../../components/layout";
import { Pill } from "../../components/ui";
import { t } from "../../i18n";
import { ago, dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { problemText } from "./addon-settings-v3-model";
import { FactList, type Fact } from "./addon-install-facts";

type Health = Schemas["AddonHealthView"];

/** The last start the server did not bring off; one that went well tells nothing the state does not. */
export function Outcome({ outcome }: { outcome: AddonInstall["outcome"] }) {
  if (!outcome || outcome.state === "done") return null;
  const why = localized(outcome.text, outcome.code ?? "");
  return (
    <div className="banner err items-start" role="status">
      <div className="min-w-0 break-words">
        <p>
          {t(`addonInstall.outcome.${outcome.state}`)}
          {outcome.version ? `, ${t("addonInstall.outcome.version", { version: outcome.version })}` : ""}
          {why ? `. ${why}` : ""}
        </p>
        {outcome.error ? <p className="mono mt-1 text-xs break-all">{outcome.error}</p> : null}
      </div>
    </div>
  );
}

const REPORT = { ok: { tone: "ok", text: "addonInstall.health.reportOk" }, degraded: { tone: "warn", text: "addonInstall.health.reportDegraded" } } as const;
const CHECK_TONE = { ok: "ok", warn: "warn", fail: "bad" } as const;

export function HealthCard({ health }: { health: Health | undefined }) {
  return (
    <Card title={t("addonInstall.health.title")}>{health ? <FactList facts={factsOf(health)} /> : <p className="muted">{t("addonInstall.health.none")}</p>}</Card>
  );
}

function factsOf({ session_at, sdk, lanes, unread_since, report, check, refusal, migration }: Health): Fact[] {
  const facts: Fact[] = [[t("addonInstall.health.session"), session_at ? <span title={dateTime(session_at)}>{ago(session_at)}</span> : t("addonInstall.health.none")]];
  if (sdk) facts.push([t("addonInstall.health.sdk"), <bdi className="mono text-xs">{sdk}</bdi>]);
  if (lanes.length > 0) facts.push([t("addonInstall.health.lanes"), <Lanes lanes={lanes} />]);
  if (unread_since) facts.push([t("addonInstall.health.unread"), t("addonInstall.health.unreadSince", { when: dateTime(unread_since) })]);
  if (report) {
    const { tone, text } = REPORT[report.status];
    facts.push([
      t("addonInstall.health.report"),
      <Said tone={tone} text={t(text)} at={report.at}>
        {localized(report.message, report.code ?? "")}
      </Said>,
    ]);
  }
  if (check) {
    facts.push([
      t("addonInstall.health.check"),
      <>
        <Said tone={CHECK_TONE[check.status]} text={t(`addonInstall.health.checkStatus.${check.status}`)} at={check.at} />
        {check.problems.length > 0 ? (
          <ul className="mt-1 list-disc pl-4">
            {check.problems.map((p, i) => (
              <li key={i} className="break-words">
                {p.field ? <bdi className="mono text-xs">{p.field}: </bdi> : null}
                <bdi>{problemText(p)}</bdi>
              </li>
            ))}
          </ul>
        ) : null}
      </>,
    ]);
  }
  if (refusal) facts.push([t("addonInstall.health.refusal"), `${localized(refusal.text, refusal.code)}, ${ago(refusal.at)}`]);
  if (migration) {
    const { from, to, failures, failed, code } = migration;
    facts.push([
      t("addonInstall.health.migration"),
      <>
        {t("addonInstall.health.migrationOf", { from, to, n: failures })}
        {code ? <bdi className="mono text-xs"> {code}</bdi> : null}
        {failed ? <p className="text-[var(--berry-600)]">{t("addonInstall.health.migrationFailed")}</p> : null}
      </>,
    ]);
  }
  return facts;
}

function Said({ tone, text, at, children }: { tone: "ok" | "warn" | "bad"; text: string; at: string; children?: string }) {
  return (
    <>
      <span className="flex flex-wrap items-center gap-2">
        <Pill tone={tone}>{text}</Pill>
        <span className="text-xs text-[var(--ink-500)]">{ago(at)}</span>
      </span>
      {children ? <bdi className="mt-1 block break-words">{children}</bdi> : null}
    </>
  );
}

function Lanes({ lanes }: { lanes: Health["lanes"] }): ReactNode {
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1">
      {lanes.map(({ lane, works }) => (
        <li key={lane}>
          <span className="mono text-xs">{lane}</span>: {works ? t("addonInstall.health.laneOk") : <span className="text-[var(--honey-600)]">{t("addonInstall.health.laneSilent")}</span>}
        </li>
      ))}
    </ul>
  );
}
