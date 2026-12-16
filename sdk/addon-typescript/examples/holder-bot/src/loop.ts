import { sleep } from "./problem.ts";
import { logWarn } from "./log.ts";

// Runs one long-poll step forever. A failed step waits longer each time, up to 30 s, so a
// panel restart does not turn into a storm of requests from every add-on.

const FIRST_BACKOFF_MS = 1_000;
const MAX_BACKOFF_MS = 30_000;

export async function runForever(name: string, step: (signal: AbortSignal) => Promise<void>, signal: AbortSignal): Promise<void> {
  let backoff = FIRST_BACKOFF_MS;
  while (!signal.aborted) {
    try {
      await step(signal);
      backoff = FIRST_BACKOFF_MS;
    } catch (err) {
      if (signal.aborted) return;
      logWarn(`${name} step failed`, { error: String(err), wait_ms: backoff });
      await sleep(backoff, signal);
      backoff = Math.min(backoff * 2, MAX_BACKOFF_MS);
    }
  }
}
