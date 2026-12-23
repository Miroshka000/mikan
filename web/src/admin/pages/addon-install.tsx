// The card of an installed addon of protocol v3: how it does and what may be done about it, what it may
// do, what it did, its settings.
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Blocks } from "lucide-react";
import { ApiError } from "../../api/client";
import { useAddonInstall, useAddonPages, useAddonSettings, useAddonsV3, type AddonInstall } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { Tabs } from "../../components/tabs";
import { Button, EmptyState, PageHeader, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { ADDON_INSTALL_TABS, type AddonInstallSearch } from "../search";
import { ActivityTab } from "./addon-activity";
import { InstallActions } from "./addon-install-actions";
import { FactsCard } from "./addon-install-facts";
import { RightsCard } from "./addon-install-grant";
import { HealthCard, Outcome } from "./addon-install-health";
import { reasonsOf, stateOf } from "./addon-install-model";
import { UpdateCard, VersionButtons } from "./addon-install-update";
import { BackToAddons } from "./addon-row";
import { AddonSettingsCard } from "./addon-settings-v3";
import { ADDON_ID_RE } from "./market-common";
import { PaymentMethodSettings } from "./payment-method-v3";

type Tab = (typeof ADDON_INSTALL_TABS)[number];

export function AddonInstallPage() {
  const { iid = "" } = useParams({ strict: false }) as { iid?: string };
  const isHere = useAddonsV3() && ADDON_ID_RE.test(iid);
  const card = useAddonInstall(iid, isHere);
  const isGone = !isHere || (card.error instanceof ApiError && card.error.status === 404);
  const view = isGone ? undefined : card.data;
  const name = view ? localized(view.name, view.ref) : iid;
  return (
    <>
      <PageHeader
        title={name}
        sub={view ? `${view.ref} · v${view.version}` : undefined}
        actions={
          <>
            {view?.state === "running" || view?.state === "degraded" ? <PageLinks iid={iid} /> : null}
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
          {(installed) => <InstallTabs key={iid} view={installed} name={name} />}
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
  const { tab = "overview" } = useSearch({ strict: false }) as AddonInstallSearch;
  const navigate = useNavigate();
  const secrets = useAddonSettings(view.iid).data?.secrets ?? {};
  const isReenter = Object.values(secrets).some((s) => s.state === "reenter");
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
      <Tabs
        id="addon-install"
        label={t("addonInstall.tabs.label")}
        tabs={ADDON_INSTALL_TABS.map((id) => ({ id, label: t(`addonInstall.tabs.${id}`), alert: id === "settings" && isReenter ? t("addonInstall.reenterTab") : undefined }))}
        value={tab}
        onChange={go}
      >
        {tab === "rights" ? (
          <RightsCard view={view} name={name} readOnly={readOnly} />
        ) : tab === "activity" ? (
          <ActivityTab view={view} name={name} />
        ) : tab === "settings" ? (
          <InstallSettings view={view} />
        ) : (
          <Overview view={view} name={name} readOnly={readOnly} />
        )}
      </Tabs>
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
      <HealthCard health={view.health} />
      <FactsCard view={view} />
    </>
  );
}
