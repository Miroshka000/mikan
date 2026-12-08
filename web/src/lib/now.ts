import { useEffect, useState } from "react";

// How far the server's clock is ahead of this device's, in ms. The times the server sends (a
// support access's end, a ban's, a pending update's start) are its clock's: a device whose
// clock is hours off (a time zone set wrong and the hours moved by hand) hid a live support
// access and its «Отозвать», or called a fresh update stuck. The Date header of every answer
// tells the server's time; it has whole seconds and comes a moment late, so a change smaller
// than CLOCK_NOISE_MS is that, not another clock.
const CLOCK_NOISE_MS = 2_000;
let offset = 0;

/** The time on the server's clock as near as the page knows it: what to compare its times with. */
export function serverNow(): number {
  return Date.now() + offset;
}

/** Learns the server's clock from the Date header of an answer that came at `receivedAt` (this device's time). */
export function noteServerDate(header: string | null, receivedAt = Date.now()): void {
  const sent = header ? Date.parse(header) : NaN;
  if (Number.isNaN(sent)) return;
  const measured = sent - receivedAt;
  if (Math.abs(measured - offset) >= CLOCK_NOISE_MS) offset = measured;
}

/** The current time on the server's clock, as a state that moves every `every` ms: a countdown that redraws itself. */
export function useNow(every = 30_000): number {
  const [now, setNow] = useState(serverNow);
  useEffect(() => {
    const id = window.setInterval(() => setNow(serverNow()), every);
    return () => window.clearInterval(id);
  }, [every]);
  return now;
}
