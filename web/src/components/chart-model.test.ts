import { describe, expect, it } from "vitest";
import type { TrafficPoint } from "../api/client";
import { dateShort, time } from "../lib/format";
import { hoveredPoint, pointLabel } from "./chart-model";

describe("a point's time on the chart", () => {
  const iso = "2026-12-11T15:00:00.000Z";

  it("is the hour for 24 hours", () => {
    expect(pointLabel("24h", iso)).toBe(time(iso));
  });

  it("is the day and the hour for 7 days", () => {
    expect(pointLabel("7d", iso)).toBe(`${dateShort(iso)}, ${time(iso)}`);
  });

  it("is the day for 30 days", () => {
    expect(pointLabel("30d", iso)).toBe(dateShort(iso));
  });
});

describe("the point the chart shows the values of", () => {
  const points: TrafficPoint[] = [
    { t: "2026-12-11T13:00:00.000Z", up: 1, down: 2 },
    { t: "2026-12-11T14:00:00.000Z", up: 3, down: 4 },
  ];

  it("is the hovered one, the first one too", () => {
    expect(hoveredPoint(points, 0, undefined)).toEqual({ index: 0, point: points[0] });
    expect(hoveredPoint(points, 1, false)?.point).toBe(points[1]);
  });

  it("is none while nothing is hovered", () => {
    expect(hoveredPoint(points, null, false)).toBeUndefined();
  });

  it("is none on a stale chart", () => {
    expect(hoveredPoint(points, 1, true)).toBeUndefined();
  });

  it("is none past the points, as after a period with fewer of them", () => {
    expect(hoveredPoint(points, 2, false)).toBeUndefined();
    expect(hoveredPoint([], 0, false)).toBeUndefined();
  });
});
