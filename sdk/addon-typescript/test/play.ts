import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { inspect } from "node:util";
import type { LogFields, Logger } from "../src/log.ts";
import { now, sleep } from "../src/time.ts";
import { onVirtualClock } from "./clock.ts";
import { Panel } from "./panel.ts";
import type { Case } from "./scenario.ts";

export const PANEL = "10.77.0.1:9443";
/** The credentials, the panel's address and the text all bodies of the scenarios have: a journal must have none of them. */
const LEAKS = /m(ab|at|bt)_|10\.77\.0\.1|sekret/;

/** What a run under test has: its panel, the file of its bootstrap and its journal. */
export interface World {
  readonly panel: Panel;
  readonly bootstrap: string;
  readonly dir: string;
  readonly logger: Logger;
}

/** Runs an addon against the panel of c until a second after its last step is served, and checks what the case wants of the end. */
export async function play(c: Case, run: (world: World, stop: AbortSignal) => Promise<void>): Promise<unknown> {
  const dir = mkdtempSync(join(tmpdir(), "mikan-sdk-test-"));
  const bootstrap = join(dir, "bootstrap");
  const journal: string[] = [];
  let failure: unknown;
  try {
    await onVirtualClock(async () => {
      const panel = new Panel(c, bootstrap);
      const stop = new AbortController();
      const over = new AbortController();
      const began = now();
      void (async () => {
        if (!c.stop_at_ms) await panel.done(over.signal);
        await sleep(c.stop_at_ms ?? 1000, over.signal);
        if (!c.want?.exit) stop.abort();
      })().catch(() => undefined);
      await run({ panel, bootstrap, dir, logger: journalOf(journal) }, stop.signal).catch((err: unknown) => (failure = err));
      over.abort();
      const [least, most] = c.want?.end_ms ?? [0, Infinity];
      const problems = panel.verdict();
      if (now() - began < least || now() - began > most) problems.push(`it ended after ${now() - began}, want ${least}-${most} ms`);
      const leak = LEAKS.exec(journal.join("\n") + String(failure ?? ""));
      if (leak) problems.push(`the journal has ${leak[0]} in it`);
      assert.deepEqual(problems, [], journal.join("\n"));
    });
  } finally {
    rmSync(dir, { recursive: true });
  }
  return failure;
}

function journalOf(lines: string[]): Logger {
  const write =
    (level: string) =>
    (message: string, fields?: LogFields): void =>
      void lines.push(`${level} ${message} ${inspect(fields, { breakLength: Infinity, depth: 8 })}`);
  return { debug: write("DEBUG"), info: write("INFO"), warn: write("WARN"), error: write("ERROR") };
}
