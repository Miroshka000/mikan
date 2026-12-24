// The card of an installed addon of protocol v3: how it does and what may be done about it, what it may
// do, what it did, the chats it publishes in, what it warns of, its settings.
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Activity, Bell, Blocks, KeyRound, LayoutDashboard, MessagesSquare, SlidersHorizontal } from "lucide-react";
import type { ReactNode } from "react";
import { ApiError } from "../../api/client";
import { useAddonInstall, useAddonPages, useAddonSettings, useAddonsV3, type AddonInstall } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card, SectionNav } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { Button, EmptyState, PageHeader, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { num } from "../../lib/format";
import { localized } from "../../lib/localized";
import type { ADDON_INSTALL_TABS, AddonInstallSearch } from "../search";
import { useUnreadAlerts } from "../use-nav";
import { ActivityTab } from "./addon-activity";
import { AlertsTab } from "./addon-alerts";
import { ChatsTab } from "./addon-chats";
import { HolderCard } from "./addon-holder";
import { InstallActions } from "./addon-install-actions";
import { FactsCard } from "./addon-install-facts";
import { RightsCard } from "./addon-install-grant";
import { HealthCard, Outcome } from "./addon-install-health";
import { isFormer, reasonsOf, stateOf, tabsOf } from "./addon-install-model";
import { UpdateCard, VersionButtons } from "./addon-install-update";
import { BackToAddons } from "./addon-row";
import { AddonSettingsCard } from "./addon-settings-v3";
import { FormerAddon } from "./addon-stopped";
import { ADDON_ID_RE } from "./market-common";
import { PaymentMethodSettings } from "./payment-method-v3";

type Tab = (typeof ADDON_INSTALL_TABS)[number];

const TAB_ICONS = { overview: LayoutDashboard, rights: KeyRound, activity: Activity, chats: MessagesSquare, alerts: Bell, settings: SlidersHorizontal } as const;

export function AddonInstallPage() {
  const { iid = "" } = useParams({ strict: false }) as { iid?: string };
  const isHere = useAddonsV3() && ADDON_ID_RE.test(iid);
  const readOnly = useSupportMode() !== undefined;
  const card = useAddonInstall(iid, isHere);
  const isGone = !isHere || (card.error instanceof ApiError && card.error.status === 404);
  const view = isGone ? undefined : card.data;
  const name = view ? localized(view.name, view.ref) : iid;
  return (
    <>
      <PageHeader
        title={name}
        sub={view ? [view.ref, view.version && `v${view.version}`].filter(Boolean).join(" · ") : undefined}
        actions={
          <>
            {view && !isFormer(view) && (view.state === "running" || view.state === "degraded") ? <PageLinks iid={iid} /> : null}
            <BackToAddons />
          </>
        }
      />
      {isGone ? (
        <section className="card glass">
          <EmptyState icon={Blocks} title={t("addonInstall.gone")} text={t("addonInstall.goneText")} />
        </section>
      ) : (
        <QueryBoundary query={card} pending={<Skeleton style={{ height: 240, borderRadius: 16 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
          {(installed) => (isFormer(installed) ? <FormerAddon key={iid} view={installed} name={name} readOnly={readOnly} /> : <InstallTabs key={iid} view={installed} name={name} />)}
        </QueryBoundary>
      )}
    </>
  );
}

/** The addon's own pages in the panel, which open while it runs; one that has none answers 404. */
function PageLinks({ iid }: { iid: string }) {
  const pages = useAddonPages(iid, true).data;
  return pages?.pages.map((p) => (
    <Link key={p.id} to="/addons/app/$id" params={{ id: iid }} search={{ page: p.id }} className="btn btn-glass">
      <bdi>{localized(p.title, p.id)}</bdi>
    </Link>
  ));
}

function InstallTabs({ view, name }: { view: AddonInstall; name: string }) {
  const readOnly = useSupportMode() !== undefined;
  const search = useSearch({ strict: false }) as AddonInstallSearch;
  const navigate = useNavigate();
  const secrets = useAddonSettings(view.iid).data?.secrets ?? {};
  const isReenter = Object.values(secrets).some((s) => s.state === "reenter");
  const unread = useUnreadAlerts()?.installs.find((u) => u.iid === view.iid)?.unread ?? 0;
  // A link to alerts opens them even once they are read and the addon no longer sends any.
  const tabs = tabsOf(view, unread > 0 || search.tab === "alerts");
  const tab = search.tab && tabs.includes(search.tab) ? search.tab : "overview";
  const badges: Partial<Record<Tab, ReactNode>> = {
    settings: isReenter ? (
      <Pill tone="warn" title={t("addonInstall.reenterTab")}>
        <span aria-hidden>!</span>
        <span className="sr-only">{t("addonInstall.reenterTab")}</span>
      </Pill>
    ) : undefined,
    alerts: unread > 0 ? <Pill tone="warn" title={t("addonAlerts.unread", { n: unread })}>{num(unread)}</Pill> : undefined,
  };
  const go = (next: Tab) => void navigate({ to: "/addons/installed/$iid", params: { iid: view.iid }, search: next === "overview" ? {} : { tab: next }, replace: true });
  return (
    <>
      {isReenter && tab !== "settings" ? (
        <div className="banner warn" role="status">
          <span className="min-w-0 flex-1">{t("addonInstall.reenter")}</span>
          <Button size="sm" onClick={() => go("settings")}>
            {t("addonInstall.tabs.settings")}
          </Button>
        </div>
      ) : null}
      <SectionNav
        label={t("addonInstall.tabs.label")}
        sections={tabs.map((id) => ({ id, label: t(`addonInstall.tabs.${id}`), icon: TAB_ICONS[id], badge: badges[id] }))}
        value={tab}
        onChange={go}
        narrow={false}
      >
        {tab === "rights" ? (
          <RightsCard view={view} name={name} readOnly={readOnly} />
        ) : tab === "activity" ? (
          <ActivityTab view={view} name={name} />
        ) : tab === "chats" ? (
          <ChatsTab view={view} readOnly={readOnly} />
        ) : tab === "alerts" ? (
          <AlertsTab iid={view.iid} name={name} readOnly={readOnly} />
        ) : tab === "settings" ? (
          <InstallSettings view={view} />
        ) : (
          <Overview view={view} name={name} readOnly={readOnly} />
        )}
      </SectionNav>
    </>
  );
}

/** The form of the settings; a payment adapter has its method over it. */
function InstallSettings({ view }: { view: AddonInstall }) {
  return view.payment ? <PaymentMethodSettings iid={view.iid} /> : <AddonSettingsCard iid={view.iid} />;
}

function Overview({ view, name, readOnly }: { view: AddonInstall; name: string; readOnly: boolean }) {
  const state = stateOf(view);
  return (
    <>
      <Card title={t("addonInstall.tabs.overview")} aside={<Pill tone={state.tone}>{state.text}</Pill>}>
        <div className="flex flex-col gap-4 text-[13px]">
          {reasonsOf(view).map((why) => (
            <p key={why}>{why}</p>
          ))}
          <Outcome outcome={view.outcome} />
          {readOnly ? (
            <p className="muted">{t("addonInstall.readOnly")}</p>
          ) : (
            <>
              <div className="flex flex-wrap gap-2 empty:hidden">
                <VersionButtons view={view} />
              </div>
              <InstallActions view={view} name={name} />
            </>
          )}
        </div>
      </Card>
      <UpdateCard view={view} />
      <HolderCard iid={view.iid} name={name} readOnly={readOnly} />
      <HealthCard health={view.health} />
      <FactsCard view={view} />
    </>
  );
}
