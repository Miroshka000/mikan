import { useNavigate, useSearch } from "@tanstack/react-router";
import { ArrowUpDown, CalendarClock, Layers, Package, Plus, Tag } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { api, unwrap, type Tariff } from "../../api/client";
import { qk, useInbounds, useNodes, usePackages, usePaymentSettings, usePools, useTariffs } from "../../api/hooks";
import { useConfirmAction } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Tabs } from "../../components/tabs";
import { Button, EmptyState, PageHeader, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { useRecordDrawer } from "../../lib/opening";
import { TARIFF_TABS, type TariffsSearch } from "../search";
import { LifecycleDrawer } from "./lifecycle";
import { PackagesCard } from "./packages";
import { PoolsCard } from "./pools";
import { useApplyTariff } from "./tariffs/apply";
import { TariffCard } from "./tariffs/card";
import { TariffDrawer } from "./tariffs/drawer";
import { TariffOrderPanel } from "./tariffs/order-panel";

const TAB_ICONS = { tariffs: Tag, pools: Layers, packages: Package } as const;

/** The id of the button that opens the tariffs' order, for the focus to come back to it. */
const ORDER_BUTTON = "tariffs-order";

export function TariffsPage() {
  const page = useTariffsPage();
  const { tab, many, ordering, setOrdering, setEdit, creating, setCreating, editor } = page;
  return (
    <>
      <PageHeader
        title={t("nav.tariffs")}
        sub={t("tariffs.subtitle")}
        actions={<HeaderActions tab={tab} orderable={tab === "tariffs" && many && !ordering} onRules={() => page.setRules(true)} onOrder={() => setOrdering(true)} onAdd={() => (tab === "tariffs" ? setEdit("new") : setCreating(tab))} />}
      />
      <Tabs
        id="tariffs"
        label={t("tariffs.sections")}
        tabs={TARIFF_TABS.map((id) => ({ id, label: t(`tariffs.tabs.${id}`), icon: TAB_ICONS[id] }))}
        value={tab}
        onChange={(next) => {
          // Another section ends the ordering: its draft goes with the panel.
          setOrdering(false);
          void page.navigate({ search: { tab: next }, replace: true });
        }}
      >
        {tab === "pools" ? (
          <PoolsCard creating={creating === "pools"} onCreateClose={() => setCreating(null)} />
        ) : tab === "packages" ? (
          <PackagesCard creating={creating === "packages"} onCreateClose={() => setCreating(null)} />
        ) : (
          <TariffsList page={page} />
        )}
      </Tabs>
      {editor.record ? <TariffDrawer key={editor.key} tariff={editor.record} open={editor.open} onClose={() => setEdit(null)} onClosed={editor.onClosed} /> : null}
      <LifecycleDrawer open={page.rules} onOpenChange={page.setRules} />
      {page.archive.dialog}
      {page.apply.dialog}
    </>
  );
}

/** The page's state: the section in the address, the lists the cards name things by, the drawers open, the order being set, and the questions before a tariff is archived or applied. */
function useTariffsPage() {
  const { tab } = useSearch({ from: "/_app/tariffs" });
  const navigate = useNavigate({ from: "/tariffs" });
  const pools = usePools();
  const poolNames = new Map((pools.data ?? []).map((p) => [p.id, p.name]));
  const packages = usePackages();
  const tariffs = useTariffs();
  const selling = usePaymentSettings().data?.enabled === true;
  const [edit, setEdit] = useState<Tariff | "new" | null>(null);
  const editor = useRecordDrawer(edit);
  const [creating, setCreating] = useState<"pools" | "packages" | null>(null);
  const [rules, setRules] = useState(false);
  const many = (tariffs.data?.length ?? 0) > 1;
  const { ordering, setOrdering, panelDone } = useOrderMode(many);
  const archive = useConfirmAction({
    mutationFn: (tr: Tariff) => unwrap(api.DELETE("/api/v1/tariffs/{id}", { params: { path: { id: tr.id } } })),
    invalidate: [qk.tariffs, qk.paymentSettings],
    okText: () => t("tariffs.archived"),
    title: (tr) => t("tariffs.archiveTitle", { name: tr.name }),
    text: () => t("tariffs.archiveText"),
    confirm: t("tariffs.archiveConfirm"),
  });
  const apply = useApplyTariff();
  const nodes = useNodes();
  const inbounds = useInbounds();
  const names = { pools: poolNames, packages: packages.data, nodes: nodes.data, inbounds: inbounds.data };
  const cardActions = { edit: setEdit, apply: apply.ask, archive: archive.ask };
  return { tab, navigate, tariffs, selling, setEdit, editor, creating, setCreating, rules, setRules, many, ordering, setOrdering, panelDone, archive, apply, names, cardActions };
}

type TariffsPageState = ReturnType<typeof useTariffsPage>;

/** The tariffs' section: their cards, the panel that sets their order in place of the cards, or a first tariff to make. */
function TariffsList({ page }: { page: TariffsPageState }) {
  return (
    <QueryBoundary
      query={page.tariffs}
      pending={
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} style={{ height: 180, borderRadius: 20 }} />
          ))}
        </div>
      }
      wrap={(state) => <section className="card glass">{state}</section>}
    >
      {(list) =>
        list.length === 0 ? (
          <section className="card glass">
            <EmptyState title={t("tariffs.emptyTitle")} text={t("tariffs.emptyText")}>
              <Button variant="primary" onClick={() => page.setEdit("new")}>
                <Plus size={18} aria-hidden /> {t("tariffs.new")}
              </Button>
            </EmptyState>
          </section>
        ) : page.ordering && list.length > 1 ? (
          <TariffOrderPanel tariffs={list} onDone={page.panelDone} />
        ) : (
          <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
            {list.map((tr, i) => (
              <TariffCard key={tr.id} tr={tr} idx={i} selling={page.selling} names={page.names} actions={page.cardActions} />
            ))}
          </div>
        )
      }
    </QueryBoundary>
  );
}

/**
 * The mode in which the admin sets the tariffs' order: the panel shows in place of the cards
 * while `ordering`. panelDone is for the panel's own buttons, saved or cancelled.
 */
function useOrderMode(many: boolean) {
  // The order shows only while the admin sets it, in place of the cards and their actions.
  const [ordering, setOrdering] = useState(false);
  // The panel's buttons go with it: once it is saved or cancelled, the button that opened it
  // takes the focus back (not when another section closed it).
  const refocus = useRef(false);
  useEffect(() => {
    if (ordering || !refocus.current) return;
    refocus.current = false;
    document.getElementById(ORDER_BUTTON)?.focus();
  }, [ordering]);
  // Tariffs archived meanwhile left one or none: there is no order to set, and the mode does not
  // wait to come back by itself when a second one appears.
  useEffect(() => {
    if (!many) setOrdering(false);
  }, [many]);
  const panelDone = () => {
    refocus.current = true;
    setOrdering(false);
  };
  return { ordering, setOrdering, panelDone };
}

/** The page's buttons: the lifecycle's rules, the tariffs' order, and a new thing of the section's own kind. */
function HeaderActions({
  tab,
  orderable,
  onRules,
  onOrder,
  onAdd,
}: {
  tab: TariffsSearch["tab"];
  /** The order can be set: on the tariffs' tab, with more than one, while it is not being set. */
  orderable: boolean;
  onRules: () => void;
  onOrder: () => void;
  onAdd: () => void;
}) {
  return (
    <>
      <Button onClick={onRules} aria-label={t("lifecycle.open")}>
        <CalendarClock size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("lifecycle.open")}</span>
      </Button>
      {orderable ? (
        <Button id={ORDER_BUTTON} onClick={onOrder} aria-label={t("tariffs.orderEdit")}>
          <ArrowUpDown size={18} aria-hidden />
          <span className="max-[760px]:hidden">{t("tariffs.orderEdit")}</span>
        </Button>
      ) : null}
      {/* Each section adds its own kind of thing from the same place. */}
      <Button variant="primary" onClick={onAdd}>
        <Plus size={18} aria-hidden />
        <span className="max-[760px]:hidden">{tab === "pools" ? t("pools.add") : tab === "packages" ? t("packages.add") : t("tariffs.new")}</span>
      </Button>
    </>
  );
}
