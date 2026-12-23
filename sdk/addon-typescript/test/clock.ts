const TURNS = 4; // of the event loop until what follows from a timer has happened
const LIMIT_MS = 24 * 3600 * 1000;
/** How long a file may take to be read while nothing waits on the clock, by the clock on the wall. */
const FILES_MS = 5000;

interface Timer {
  readonly at: number;
  readonly order: number;
  readonly run: () => void;
}

/**
 * Runs work on a clock of its own, which jumps to the next timer once nothing else is left to do.
 * Work may read files before its first timer, and waits for nothing else of the world outside.
 */
export async function onVirtualClock(work: () => Promise<void>): Promise<void> {
  const real = { setTimeout: globalThis.setTimeout, clearTimeout: globalThis.clearTimeout, now: performance.now };
  const timers = new Set<Timer>();
  let time = 0;
  let order = 0;
  globalThis.setTimeout = ((run: () => void, ms = 0) => {
    const timer = { at: time + Math.max(Math.trunc(ms), 1), order: order++, run };
    timers.add(timer);
    return timer;
  }) as unknown as typeof setTimeout;
  globalThis.clearTimeout = ((timer?: Timer) => void (timer && timers.delete(timer))) as unknown as typeof clearTimeout;
  performance.now = () => time;
  let over = false;
  const done = work().finally(() => (over = true));
  done.catch(() => undefined);
  let idleSince: number | undefined;
  try {
    for (;;) {
      for (let i = 0; i < TURNS; i++) await new Promise((resolve) => setImmediate(resolve));
      if (over) break;
      const next = [...timers].sort((a, b) => a.at - b.at || a.order - b.order)[0];
      if (next === undefined) {
        idleSince ??= Date.now();
        if (Date.now() - idleSince > FILES_MS) throw new Error("the work waits for nothing");
        continue;
      }
      if (next.at > LIMIT_MS) throw new Error("the work never ends");
      idleSince = undefined;
      timers.delete(next);
      time = next.at;
      next.run();
    }
    await done;
  } finally {
    Object.assign(globalThis, { setTimeout: real.setTimeout, clearTimeout: real.clearTimeout });
    performance.now = real.now;
  }
}
