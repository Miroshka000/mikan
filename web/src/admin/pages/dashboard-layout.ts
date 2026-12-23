// Which cards the Dashboard shows and in what order, stored per browser.
import { createStorageStore } from "../../lib/storage-store";

export const DASHBOARD_CARDS = ["kpis", "traffic", "server", "attention", "top", "node_traffic"] as const;
export type DashboardCardId = (typeof DASHBOARD_CARDS)[number];

export type DashboardLayout = {
  order: DashboardCardId[];
  hidden: DashboardCardId[];
};

export const DEFAULT_DASHBOARD_LAYOUT: DashboardLayout = {
  order: [...DASHBOARD_CARDS],
  hidden: [],
};

function isCardId(v: unknown): v is DashboardCardId {
  return typeof v === "string" && (DASHBOARD_CARDS as readonly string[]).includes(v);
}

export function normalizeDashboardLayout(raw: unknown): DashboardLayout {
  if (!raw || typeof raw !== "object") return { order: [...DASHBOARD_CARDS], hidden: [] };
  const r = raw as Partial<Record<keyof DashboardLayout, unknown>>;
  const order: DashboardCardId[] = [];
  if (Array.isArray(r.order)) {
    for (const id of r.order) {
      if (isCardId(id) && !order.includes(id)) order.push(id);
    }
  }
  for (const id of DASHBOARD_CARDS) {
    if (!order.includes(id)) order.push(id);
  }
  const hidden: DashboardCardId[] = [];
  if (Array.isArray(r.hidden)) {
    for (const id of r.hidden) {
      if (isCardId(id) && !hidden.includes(id)) hidden.push(id);
    }
  }
  return { order, hidden };
}

export function isDefaultLayout(layout: DashboardLayout): boolean {
  return layout.hidden.length === 0 && layout.order.length === DASHBOARD_CARDS.length && layout.order.every((id, i) => id === DASHBOARD_CARDS[i]);
}

const store = createStorageStore("mikan.dashboard.v1", DEFAULT_DASHBOARD_LAYOUT, normalizeDashboardLayout);

export const setDashboardLayout = (next: DashboardLayout) => store.set(next, isDefaultLayout(next));
export const resetDashboardLayout = store.reset;
export const useDashboardLayout = store.use;
