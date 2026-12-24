// The data installations of before left, which the version of a window of consent may get (v3install,
// KeptData): what the admin may say of them, and what of it goes with his approval.
import type { Schemas } from "../../api/client";
import { same } from "../../lib/draft";

export type Previous = Schemas["ConsentPrevious"];
/** What becomes of the data: they go to the version from that installation, are deleted, or stay where they are. */
export type DataChoice = { from: string } | "discard" | "apart";

export const mayGive = (p: Previous): boolean => p.proof !== "none";

/**
 * The installation of the very name and key of the version, or mikan's own addon of before v3. There is one
 * of a pair, so the version takes its place whatever becomes of its data: it cannot stand beside it.
 */
const ownOf = (previous: readonly Previous[]): Previous | undefined => previous.find((p) => p.decide || p.proof === "publisher_key" || p.proof === "catalog");

/** What the admin may choose, nothing where there are no data to give. */
export function dataChoices(previous: readonly Previous[]): DataChoice[] {
  const own = ownOf(previous);
  const from = previous.filter(mayGive).map((p) => ({ from: p.iid }));
  if (!own && from.length === 0) return [];
  return [...from, own ? "discard" : "apart"];
}

/** What is chosen of them: the admin's word while the window still offers it, else what the panel does without one. */
export function dataChosen(previous: readonly Previous[], said: DataChoice | undefined): DataChoice | undefined {
  if (said && dataChoices(previous).some((choice) => same(choice, said))) return said;
  const own = ownOf(previous);
  if (own) return own.decide ? undefined : { from: own.iid };
  return previous.some(mayGive) ? "apart" : undefined;
}

/** Whether nothing is installed before the admin has said what becomes of the data. */
export const awaitsData = (previous: readonly Previous[], said: DataChoice | undefined): boolean =>
  previous.some((p) => p.decide) && dataChosen(previous, said) === undefined;

/** The choice as an approval carries it. */
export function dataAnswer(previous: readonly Previous[], said: DataChoice | undefined): { transfer_data?: string; discard_data?: true } {
  const choice = dataChosen(previous, said);
  if (choice === undefined || choice === "apart") return {};
  return choice === "discard" ? { discard_data: true } : { transfer_data: choice.from };
}

/** The installation whose data are deleted because the version takes those of another one. */
export function erasedBy(previous: readonly Previous[], choice: DataChoice | undefined): string | undefined {
  const own = ownOf(previous);
  return own && typeof choice === "object" && choice.from !== own.iid ? own.iid : undefined;
}
