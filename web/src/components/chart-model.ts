import type { TrafficPoint } from "../api/client";
import { dateShort, time } from "../lib/format";
import type { Range } from "./chart";

/** A point's time as the chart of a period names it: the day for 30 days, the day and the hour for 7, the hour for 24 hours. */
export function pointLabel(range: Range, iso: string): string {
  return range === "30d" ? dateShort(iso) : range === "7d" ? `${dateShort(iso)}, ${time(iso)}` : time(iso);
}

/** The point the pointer or the keys are on, while the chart offers values: a stale one offers none. */
export function hoveredPoint(points: TrafficPoint[], hover: number | null, stale: boolean | undefined): { index: number; point: TrafficPoint } | undefined {
  const point = !stale && hover !== null ? points[hover] : undefined;
  return point && hover !== null ? { index: hover, point } : undefined;
}
