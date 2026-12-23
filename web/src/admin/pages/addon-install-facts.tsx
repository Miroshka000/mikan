import type { ReactNode } from "react";
import type { AddonInstall } from "../../api/hooks";
import { Card } from "../../components/layout";
import { t } from "../../i18n";
import { dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { safeHref } from "../../lib/url";
import { OutLink, TierPill } from "./addon-consent-facts";
import { sourceOf } from "./addon-install-model";

export type Fact = [name: string, value: ReactNode];

export function FactList({ facts }: { facts: readonly Fact[] }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
      {facts.map(([name, value]) => (
        <div key={name} className="contents">
          <dt className="text-[var(--ink-500)]">{name}</dt>
          <dd className="min-w-0 break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** What the installation is: whose, from where, since when. */
export function FactsCard({ view }: { view: AddonInstall }) {
  const text = localized(view.description, "");
  const roles = [view.holder ? t("addonInstall.holder") : "", view.payment ? t("addonInstall.payment") : ""].filter(Boolean);
  const facts: Fact[] = [
    [t("addons.version"), <span className="num">{view.version}</span>],
    [t("addonConsent.tierLabel"), <TierPill tier={view.tier} />],
    [t("addonInstall.source"), <bdi>{sourceOf(view)}</bdi>],
    [t("addonInstall.fingerprint"), view.publisher_fp ? <span className="mono text-xs break-all">{view.publisher_fp}</span> : t("addonConsent.noPublisher")],
  ];
  if (roles.length > 0) facts.push([t("addonInstall.role"), roles.join(", ")]);
  if (view.homepage) facts.push([t("addons.homepage"), <OutLink href={safeHref(view.homepage)}>{view.homepage}</OutLink>]);
  facts.push([t("addonInstall.installedAt"), dateTime(view.created_at)], [t("addonInstall.changedAt"), dateTime(view.updated_at)]);
  return (
    <Card title={t("addonInstall.about")}>
      {text ? (
        <p className="mb-4 text-[13px] break-words whitespace-pre-line text-[var(--ink-600)]" dir="auto">
          {text}
        </p>
      ) : null}
      <FactList facts={facts} />
    </Card>
  );
}
