// What a window of consent tells and the admin does not choose: whose the version is, what it changes,
// what it adds and where data can go. Every text of the author's is plain text in a direction of its own.
import type { ReactNode } from "react";
import type { Schemas } from "../../api/client";
import { Pill } from "../../components/ui";
import { getLocale, t } from "../../i18n";
import { dateTime, num } from "../../lib/format";
import { repoHref, safeHref } from "../../lib/url";
import type { ConsentWindow } from "./addon-consent-model";
import { DangerPill } from "./addon-consent-scopes";
import { reasonText } from "./addon-install-model";
import { ShieldBanner } from "./market-parts";

const TIER_TONE = { official: "ok", verified: "ok", community: "warn", local: "warn" } as const;

export function TierPill({ tier }: { tier: ConsentWindow["tier"] }) {
  return (
    <span title={t(`addonConsent.tierHint.${tier}`)}>
      <Pill tone={TIER_TONE[tier]}>{t(`addonConsent.tier.${tier}`)}</Pill>
    </span>
  );
}

export function OutLink({ href, children }: { href: string | undefined; children: ReactNode }) {
  if (!href) return children;
  return (
    <a className="link-btn" href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h3 className="mb-2 font-semibold">{title}</h3>
      {children}
    </section>
  );
}

function Lines({ items }: { items: readonly string[] }) {
  return (
    <ul className="list-disc space-y-1 pl-4">
      {items.map((text, i) => (
        <li key={i} className="break-words">
          <bdi>{text}</bdi>
        </li>
      ))}
    </ul>
  );
}

/** Whose the version is and what will run. */
export function BuildFacts({ w }: { w: ConsentWindow }) {
  const { publisher, source, runtime } = w;
  const facts: [string, ReactNode][] = [
    [t("addons.version"), w.installed_version && w.installed_version !== w.version ? `${w.installed_version} → ${w.version}` : w.version],
    [t("addonConsent.tierLabel"), <TierPill key="tier" tier={w.tier} />],
    [
      t("addonConsent.publisher"),
      publisher ? (
        <>
          {publisher.ns}
          <span className="mono block text-xs break-all text-[var(--ink-500)]">{publisher.fp}</span>
        </>
      ) : (
        t("addonConsent.noPublisher")
      ),
    ],
  ];
  if (source) {
    facts.push([
      t("addonConsent.source"),
      <>
        <OutLink href={repoHref(source.repo)}>{source.repo}</OutLink>
        <span className="mono block text-xs break-all text-[var(--ink-500)]">{source.commit}</span>
      </>,
    ]);
  }
  if (w.homepage) facts.push([t("addons.homepage"), <OutLink key="home" href={safeHref(w.homepage)}>{w.homepage}</OutLink>]);
  facts.push([
    t(`addonConsent.runtime.${runtime.type}`),
    <span key="run" className="mono text-xs break-all">
      {runtime.image ? `${runtime.image}@${w.digest}` : w.digest}
    </span>,
  ]);
  if (runtime.mem_mb) facts.push([t("addonConsent.resources"), t("addonConsent.resourcesOf", { mem: num(runtime.mem_mb), cpus: (runtime.cpus ?? 0).toLocaleString(getLocale()) })]);
  facts.push([t("addonConsent.storage"), w.kv_limit_mib ? t("addonConsent.storageOf", { n: num(w.kv_limit_mib) }) : t("addonConsent.storageNoLimit")]);
  return (
    <>
      {w.description ? (
        <p className="break-words whitespace-pre-line text-[var(--ink-600)]" dir="auto">
          {w.description}
        </p>
      ) : null}
      {publisher?.former_key ? <ShieldBanner>{t("addonConsent.formerKey")}</ShieldBanner> : null}
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2">
        {facts.map(([name, value]) => (
          <div key={name} className="contents">
            <dt className="text-[var(--ink-500)]">{name}</dt>
            <dd className="min-w-0 break-words">{value}</dd>
          </div>
        ))}
      </dl>
    </>
  );
}

/** What an image built on this server was made of. The lines are the Dockerfile's, whoever wrote it. */
export function ImageOrigin({ build }: { build: ConsentWindow["build"] }) {
  if (!build) return null;
  return (
    <Section title={t("addonConsent.build.title")}>
      <p className="mb-2 text-[var(--ink-500)]">{t("addonConsent.build.text", { at: dateTime(build.built_at) })}</p>
      <div className="mono text-xs break-all">
        <Lines items={build.from} />
      </div>
      {build.external.length > 0 ? (
        <>
          <p className="mt-3 mb-1">{t("addonConsent.build.external")}</p>
          <div className="mono text-xs break-all">
            <Lines items={build.external} />
          </div>
        </>
      ) : null}
      <p className="mt-3 text-xs text-[var(--ink-500)]">
        {t("addonConsent.build.context")} <span className="mono break-all">{build.context_sha256}</span>
      </p>
    </Section>
  );
}

const CHANGES = ["replaced", "added", "widened", "withheld", "narrowed", "removed"] as const;

/** The changes the admin's consent is asked for. */
const ASKS: ReadonlySet<string> = new Set(["replaced", "added", "widened"]);

/** The changes by what they do. A new key of the publisher asks for consent as what widens does, and widens nothing. */
function changesOf(diff: ConsentWindow["diff"]) {
  const isKey = (c: Schemas["ConsentChange"]) => c.axis === "publisher";
  return { ...diff, replaced: diff.widened.filter(isKey), widened: diff.widened.filter((c) => !isKey(c)) };
}

/** What keeps the installation from running until this approval: the admin has to know that it lifts it. */
export function Suspension({ suspended }: { suspended: ConsentWindow["suspended"] }) {
  if (!suspended) return null;
  return (
    <ShieldBanner tone="err">
      <span className="block font-medium">{t("addonConsent.suspended.since", { at: dateTime(suspended.at) })}</span>
      <span className="block">{reasonText(suspended.reason)}</span>
      <span className="block">{t("addonConsent.suspended.lifts")}</span>
    </ShieldBanner>
  );
}

/** What the version changes beside the one that works now. */
export function Changes({ w }: { w: ConsentWindow }) {
  if (!w.installed_version) return null;
  const diff = changesOf(w.diff);
  const groups = CHANGES.filter((kind) => diff[kind].length > 0);
  return (
    <Section title={t("addonConsent.changes")}>
      {diff.base_unknown ? <p className="mb-2 text-[var(--honey-600)]">{t("addonConsent.baseUnknown")}</p> : null}
      {groups.length === 0 ? <p className="text-[var(--ink-500)]">{t("addonConsent.noChanges")}</p> : null}
      {groups.map((kind) => (
        <div key={kind} className="mb-3">
          <p className={ASKS.has(kind) ? "mb-1 font-medium text-[var(--honey-600)]" : "mb-1 font-medium"}>{t(`addonConsent.diff.${kind}`)}</p>
          <Lines items={diff[kind].map((c) => c.text)} />
        </div>
      ))}
    </Section>
  );
}

/** What a payment addon's version waits to be filled in. */
export function Unfilled({ unfilled }: { unfilled: Schemas["ConsentUnfilled"] | undefined }) {
  if (!unfilled) return null;
  return (
    <div className="banner warn items-start" role="note">
      <div className="min-w-0">
        <p>{unfilled.note}</p>
        <ul className="mt-1 list-disc pl-4">
          {unfilled.items.map((item) => (
            <li key={`${item.kind} ${item.name}`} className="break-words">
              <bdi>{item.title}</bdi> ({t(`addonConsent.unfilled.${item.kind}`)})
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

/** What the addon reads beside every way it can send it. */
export function Pairs({ pairs }: { pairs: ConsentWindow["pairs"] }) {
  if (pairs.length === 0) return null;
  return (
    <Section title={t("addonConsent.pairs")}>
      <ul className="space-y-2">
        {pairs.map((p, i) => (
          <li key={i} className="break-words">
            <span className="font-medium">{p.reads}</span>
            <span className="text-[var(--ink-500)]"> → {p.to.length > 0 ? p.to.join(", ") : t("addonConsent.nowhere")}</span>
          </li>
        ))}
      </ul>
    </Section>
  );
}

/** The hosts the addon goes to, those its links lead to, and its secrets. */
export function Outside({ w }: { w: ConsentWindow }) {
  return (
    <>
      <Section title={t("addonConsent.egress")}>{w.egress.length > 0 ? <Lines items={w.egress} /> : <p className="text-[var(--ink-500)]">{t("addonConsent.noEgress")}</p>}</Section>
      {w.links.length > 0 ? (
        <Section title={t("addonConsent.links")}>
          <Lines items={w.links} />
        </Section>
      ) : null}
      {w.secrets.length > 0 ? (
        <Section title={t("addonConsent.secrets")}>
          <ul className="space-y-2">
            {w.secrets.map((s) => (
              <li key={s.name} className="break-words">
                <bdi className="font-medium">{s.title}</bdi> <span className="mono text-xs text-[var(--ink-500)]">{s.name}</span>
                <p className="text-xs text-[var(--ink-500)]">{s.text}</p>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
    </>
  );
}

/** What the addon adds to the panel, and what of its manifest does not work yet. */
export function Contributions({ w }: { w: ConsentWindow }) {
  // Most of what waits waits for the same thing: each reason is said once, over all it is of.
  const waiting = new Map<string, string[]>();
  for (const { note, title } of w.inactive) waiting.set(note, [...(waiting.get(note) ?? []), title]);
  return (
    <>
      {w.contributions.length > 0 ? (
        <Section title={t("addonConsent.contributions")}>
          <ul className="space-y-2">
            {w.contributions.map((c) => (
              <li key={c.point} className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 break-words">
                  {c.text}
                  {c.items?.length ? <bdi className="text-[var(--ink-500)]">: {c.items.join(", ")}</bdi> : null}
                </span>
                {c.danger ? <DangerPill danger={c.danger} /> : null}
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
      {waiting.size > 0 ? (
        <Section title={t("addonConsent.inactive")}>
          {[...waiting].map(([note, titles]) => (
            <div key={note} className="mb-3">
              <p className="break-words">{titles.join(", ")}</p>
              <p className="mt-1 text-xs text-[var(--ink-500)]">{note}</p>
            </div>
          ))}
        </Section>
      ) : null}
    </>
  );
}
