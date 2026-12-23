// Parses and formats Telegram ID lists for repeatable trial test accounts.

const MAX_TEST_IDS = 50;

/** Parses comma/space/newline-separated positive Telegram IDs; returns null on invalid input. */
export function parseTrialTestIDs(raw: string): number[] | null {
  const tokens = raw
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const out: number[] = [];
  const seen = new Set<number>();
  for (const tok of tokens) {
    if (!/^\d+$/.test(tok)) return null;
    const n = Number(tok);
    if (!Number.isSafeInteger(n) || n <= 0) return null;
    if (!seen.has(n)) {
      seen.add(n);
      out.push(n);
    }
  }
  if (out.length > MAX_TEST_IDS) return null;
  return out;
}

export function formatTrialTestIDs(ids: readonly number[] | undefined): string {
  return (ids ?? []).join(", ");
}
