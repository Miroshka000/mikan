import { Boxes } from "lucide-react";
import { useState, type CSSProperties } from "react";
import { apiCodeText, codeText, type Schemas } from "../../api/client";
import { useAddonCatalog, useAddonsV3, type ConsentTarget } from "../../api/hooks";
import { Drawer } from "../../components/overlay";
import { Button, EmptyState, ErrorState, Pill, Skeleton } from "../../components/ui";
import { t, tMaybe } from "../../i18n";
import { dateShort, dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { useRecordDrawer } from "../../lib/opening";
import { repoHref } from "../../lib/url";
import type { AddonKind } from "../search";
import { AddonConsentDrawer } from "./addon-consent";
import { OutLink, TierPill } from "./addon-consent-facts";
import { behind, isOpenPlace, itemsV3, placeOf, placesV3, targetOf, type CatalogPlace, type CatalogV3, type CatalogV3Item, type CatalogV3Tab } from "./addons-catalog-v3-model";
import { ShieldBanner } from "./market-parts";

/**
 * The addons of protocol v3 a tab offers, over those of the older protocols, whose heading follows.
 * On a panel without v3 only what the server lacks for them, and nothing where the tab shows one kind:
 * an addon of v3 has none.
 */
export function AddonsV3Section({ tab, q, kind }: { tab: CatalogV3Tab; q: string; kind: AddonKind | undefined }) {
  const hasV3 = useAddonsV3();
  if (kind) return null;
  if (!hasV3) return <OffBanner />;
  return (
    <>
      <Catalog tab={tab} q={q} />
      <h2 className="addon-group-title">{t("addonCatalog.older")}</h2>
    </>
  );
}

/** Why this server runs no addons v3; nothing where it lacks nothing for them, or the release has none. */
function OffBanner() {
  const { data } = useAddonCatalog();
  const code = data?.off?.code;
  if (!code) return null;
  return (
    <div className="banner warn" role="status">
      <span className="min-w-0 flex-1 break-words">
        {t("addonCatalog.offTitle")} {tMaybe(`addonCatalog.off.${code}`) ?? t("addonCatalog.offOther", { code })}
      </span>
    </div>
  );
}

/** How fresh the signed indexes are, a card of each addon, its versions, and the window of consent, the one way any of them goes in. */
function Catalog({ tab, q }: { tab: CatalogV3Tab; q: string }) {
  const catalog = useAddonCatalog();
  const [target, setTarget] = useState<ConsentTarget | null>(null);
  const [opened, setOpened] = useState<CatalogV3Item | null>(null);
  const details = useRecordDrawer(opened);
  const ask = (next: ConsentTarget) => {
    setOpened(null);
    setTarget(next);
  };
  const view = catalog.data;
  return (
    <section className="flex flex-col gap-3" aria-label={t("addonCatalog.title")}>
      <h2 className="addon-group-title">{t("addonCatalog.title")}</h2>
      {view ? (
        <Offer view={view} tab={tab} q={q} onOpen={setOpened} onAsk={ask} />
      ) : catalog.isError ? (
        <div className="card glass">
          <ErrorState text={codeText(catalog.error)} onRetry={catalog.isFetching ? undefined : () => void catalog.refetch()} />
        </div>
      ) : (
        <div aria-busy aria-label={t("common.loading")}>
          <Skeleton style={{ height: 160, borderRadius: 16 }} />
        </div>
      )}
      {details.record ? <VersionsDrawer key={details.key} item={details.record} open={details.open} onClose={() => setOpened(null)} onClosed={details.onClosed} onAsk={ask} /> : null}
      <AddonConsentDrawer target={target} onClose={() => setTarget(null)} />
    </section>
  );
}

type Ask = (target: ConsentTarget) => void;

const placeName = (p: CatalogPlace): string => p.title ? t("addonInstall.fromNamed", { title: p.title }) : t(`addonCatalog.place.${p.kind}`);

function Offer({ view, tab, q, onOpen, onAsk }: { view: CatalogV3; tab: CatalogV3Tab; q: string; onOpen: (item: CatalogV3Item) => void; onAsk: Ask }) {
  const { stale, failed, absent, reading } = placesV3(view, tab);
  const items = itemsV3(view, tab, q);
  return (
    <>
      {stale.map((p) => (
        <div key={`${p.kind} ${p.source_id ?? 0}`} className="banner warn" role="status">
          <span className="min-w-0 flex-1 break-words">
            {t("addonCatalog.stale", { place: placeName(p), until: p.until ? dateTime(p.until) : "—", now: dateTime(view.now) })}
            {p.error ? ` ${apiCodeText(p.error)}` : ""}
          </span>
        </div>
      ))}
      {failed.map((p) => (
        <div key={`${p.kind} ${p.source_id ?? 0}`} className="banner warn" role="status">
          <span className="min-w-0 flex-1 break-words">
            {placeName(p)}: {apiCodeText(p.error ?? "")}
          </span>
        </div>
      ))}
      {items.length > 0 ? (
        <ul className="addon-catalog" aria-label={t("addonCatalog.title")}>
          {items.map((item, i) => (
            <CardV3 key={`${item.kind} ${item.source_id ?? 0} ${item.ref}`} view={view} item={item} index={i} onOpen={onOpen} onAsk={onAsk} />
          ))}
        </ul>
      ) : q.trim() ? (
        <p className="muted">{t("addons.nothingFound")}</p>
      ) : reading ? (
        <p className="muted" role="status">
          {t("addonCatalog.reading")}
        </p>
      ) : absent ? (
        <div className="card glass">
          <EmptyState icon={Boxes} title={t("addonCatalog.none")} text={t(`addonCatalog.noneText.${tab}`)} />
        </div>
      ) : failed.length > 0 ? null : (
        <p className="muted">{t("addonCatalog.empty")}</p>
      )}
    </>
  );
}

function AgainstNote({ against }: { against: Schemas["AddonAgainst"] }) {
  return (
    <ShieldBanner tone="err" role="note">
      {apiCodeText(against.code)}
      {against.note ? <bdi className="block">{against.note}</bdi> : null}
      {against.min_safe_version ? <span className="block">{t("addonCatalog.minSafe", { version: against.min_safe_version })}</span> : null}
    </ShieldBanner>
  );
}

function CardV3({ view, item, index, onOpen, onAsk }: { view: CatalogV3; item: CatalogV3Item; index: number; onOpen: (item: CatalogV3Item) => void; onAsk: Ask }) {
  const name = localized(item.name, item.ref);
  const text = localized(item.description, "");
  const place = placeOf(view, item);
  const canInstall = isOpenPlace(view, item) && !item.against;
  const updates = behind(item);
  return (
    <li className="addon-card card glass reveal" style={{ "--i": Math.min(index, 8) } as CSSProperties}>
      <div className="min-w-0">
        <h3 className="addon-card-title" dir="auto">
          {name}
        </h3>
        <div className="mt-0.5 text-xs break-all text-[var(--ink-500)]">
          <span className="mono">{item.ref}</span> · <span className="num">v{item.version}</span>
        </div>
      </div>
      {text ? (
        <p className="addon-card-text" dir="auto">
          {text}
        </p>
      ) : null}
      <div className="flex flex-wrap items-center gap-1">
        <TierPill tier={item.tier} />
        {item.kind === "source" && place ? (
          <span className="tag">
            <bdi>{placeName(place)}</bdi>
          </span>
        ) : null}
        {item.installed.map((own) => (
          <Pill key={own.iid} tone="ok">
            {t("addonCatalog.installed", { version: own.version })}
          </Pill>
        ))}
      </div>
      {item.against ? <AgainstNote against={item.against} /> : null}
      <div className="addon-card-foot">
        <Button size="sm" variant="ghost" aria-label={`${t("addonCatalog.versions")}: ${name}`} onClick={() => onOpen(item)}>
          {t("addonCatalog.versions")}
        </Button>
        {item.installed.length === 0 ? (
          <Button size="sm" variant="primary" disabled={!canInstall} aria-label={`${t("addons.install")}: ${name}`} onClick={() => onAsk(targetOf(item, item.version))}>
            {t("addons.install")}
          </Button>
        ) : (
          updates.map((own) => (
            <Button key={own.iid} size="sm" disabled={!canInstall} aria-label={`${t("addons.update")}: ${name}, ${own.iid}`} onClick={() => onAsk(targetOf(item, item.version, own.iid))}>
              {t("addons.update")}
            </Button>
          ))
        )}
      </div>
    </li>
  );
}

/** One addon with its publisher and versions, any of which that may be installed the admin can ask consent for. */
export function VersionsDrawer({ item, open, onClose, onClosed, onAsk }: { item: CatalogV3Item; open: boolean; onClose: () => void; onClosed: () => void; onAsk: Ask }) {
  const catalog = useAddonCatalog(item.ref);
  const view = catalog.data;
  const read = view?.addons.find((i) => i.kind === item.kind && i.source_id === item.source_id);
  const details = read?.details;
  return (
    <Drawer open={open} onOpenChange={(v) => !v && onClose()} onClosed={onClosed} title={localized(item.name, item.ref)} meta={item.ref}>
      {view && read && details ? (
        <div className="flex flex-col gap-4 pt-1 text-[13px]">
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2">
            <dt className="text-[var(--ink-500)]">{t("addonConsent.publisher")}</dt>
            <dd className="mono text-xs break-all">{details.publisher_fp}</dd>
            {details.repo ? (
              <>
                <dt className="text-[var(--ink-500)]">{t("addonConsent.source")}</dt>
                <dd className="break-all">
                  <OutLink href={repoHref(details.repo)}>{details.repo}</OutLink>
                </dd>
              </>
            ) : null}
          </dl>
          {read.against ? <AgainstNote against={read.against} /> : null}
          {isOpenPlace(view, read) ? null : <p className="text-[var(--honey-600)]">{t("errors.api.catalog_stale")}</p>}
          <ul className="flex flex-col gap-3">
            {details.versions.map((v) => (
              <VersionRow key={v.version} v={v} item={read} canAsk={isOpenPlace(view, read)} onAsk={onAsk} />
            ))}
          </ul>
        </div>
      ) : catalog.isError || (view && !catalog.isFetching) ? (
        <ErrorState text={catalog.isError ? codeText(catalog.error) : t("errors.api.catalog_unavailable")} onRetry={catalog.isFetching ? undefined : () => void catalog.refetch()} />
      ) : (
        <div aria-busy aria-label={t("common.loading")}>
          <Skeleton style={{ height: 160, borderRadius: 16 }} />
        </div>
      )}
    </Drawer>
  );
}

function VersionRow({ v, item, canAsk, onAsk }: { v: Schemas["AddonVersionView"]; item: CatalogV3Item; canAsk: boolean; onAsk: Ask }) {
  const own = item.installed.find((i) => i.version === v.version);
  const others = item.installed.filter((i) => i.version !== v.version);
  // An installation keeps its publisher, so there is mostly one to move to the version.
  const targets = item.installed.length === 0 ? [undefined] : others.map((i) => i.iid);
  return (
    <li className="panel-soft flex flex-wrap items-center gap-2 p-3">
      <span className="num font-medium">v{v.version}</span>
      <span className="text-xs text-[var(--ink-500)]">{dateShort(v.published_at)}</span>
      {own ? <Pill tone="ok">{t("addons.installed")}</Pill> : null}
      {v.revoked ? <Pill tone="bad">{t("addonCatalog.revoked")}</Pill> : v.unsafe ? <Pill tone="bad">{t("addonCatalog.unsafe")}</Pill> : null}
      {canAsk && !v.revoked && !v.unsafe
        ? targets.map((iid) => (
            <Button key={iid ?? ""} size="sm" className="ml-auto" aria-label={`${t("addonCatalog.choose")}: ${v.version}${iid ? `, ${iid}` : ""}`} onClick={() => onAsk(targetOf(item, v.version, iid))}>
              {t("addonCatalog.choose")}
            </Button>
          ))
        : null}
      {v.reason ? (
        <p className="w-full text-xs break-words text-[var(--ink-500)]">
          <bdi>{v.reason}</bdi>
        </p>
      ) : null}
    </li>
  );
}
