// The protocols in the node cards of the servers page: each node's own, what a tag shows, and
// how a long list folds. Kept pure (no API client), so the rules are tested in node.
import type { Inbound } from "../../../api/client";
import { hasTag } from "../../../components/tags";

/** A folded list shows its first rows, and those that need a look wherever they stand. */
export const FOLDED_ROWS = 4;
/** Folding that would leave out fewer rows than this shows the list whole: a button for one row is noise. */
const MIN_FOLDED = 2;

type Tagged = { tags: string[] };

/** The tag the filter applies: one that nothing has any more (removed meanwhile) filters nothing. */
export function activeTag(tag: string, items: readonly Tagged[]): string {
  return tag && items.some((x) => hasTag(x.tags, tag)) ? tag : "";
}

/** Each node's protocols, in the panel's order. */
export function groupByNode<R extends { node_id: number }>(rows: readonly R[]): ReadonlyMap<number, readonly R[]> {
  const out = new Map<number, R[]>();
  for (const r of rows) {
    const own = out.get(r.node_id);
    if (own) own.push(r);
    else out.set(r.node_id, [r]);
  }
  return out;
}

/** The nodes a tag shows, and of each the protocols it shows. */
export type TagView<N, R> = { nodes: readonly N[]; rows: ReadonlyMap<number, readonly R[]> };

/**
 * What a tag shows: a node that has it, whole; another node, only its protocols that have it,
 * and nothing of it when none does. Without a tag, everything.
 */
export function tagView<N extends Tagged & { id: number }, R extends Tagged>(nodes: readonly N[], grouped: ReadonlyMap<number, readonly R[]>, tag: string): TagView<N, R> {
  if (!tag) return { nodes, rows: grouped };
  const shown: N[] = [];
  const rows = new Map<number, readonly R[]>();
  for (const n of nodes) {
    const own = grouped.get(n.id) ?? [];
    const whole = hasTag(n.tags, tag);
    const tagged = whole ? own : own.filter((r) => hasTag(r.tags, tag));
    if (!whole && tagged.length === 0) continue;
    shown.push(n);
    rows.set(n.id, tagged);
  }
  return { nodes: shown, rows };
}

/** The protocols on screen, across the nodes shown. */
export function shownRows<N extends { id: number }, R>(v: TagView<N, R>): R[] {
  return v.nodes.flatMap((n) => v.rows.get(n.id) ?? []);
}

/** A list as it shows: `hidden` is how many rows folding leaves out (0: the list cannot fold). */
export type Folded<R> = { shown: readonly R[]; hidden: number };

/** A long list folded: its first rows and the ones `keep` holds in sight (a problem, a tick), in their places. */
export function foldRows<R>(rows: readonly R[], expanded: boolean, keep: (row: R) => boolean): Folded<R> {
  const short = rows.filter((r, i) => i < FOLDED_ROWS || keep(r));
  const hidden = rows.length - short.length;
  if (hidden < MIN_FOLDED) return { shown: rows, hidden: 0 };
  return { shown: expanded ? rows : short, hidden };
}

type Watched = Pick<Inbound, "enabled" | "status" | "sni_clash"> & { auto: Pick<Inbound["auto"], "cut_off" | "target_ok"> };

/**
 * Something is wrong with a protocol that is on: its listener, its name behind the shared 443,
 * its masking site, devices that cannot reach it, or where its traffic leaves (`exitProblem`).
 */
export function needsLook(i: Watched, exitProblem: boolean): boolean {
  return i.enabled && (exitProblem || i.status === "error" || !!i.sni_clash || i.auto.target_ok === false || i.auto.cut_off);
}

/**
 * Where «Порядок в подписке» leads: with several nodes to their order (its servers' order is a
 * step further), with one to its servers at once, and nowhere with nothing to order.
 */
export function orderEntry(nodes: number, protocols: number): "nodes" | "servers" | null {
  if (nodes > 1) return "nodes";
  return nodes === 1 && protocols > 0 ? "servers" : null;
}

/** The ticked ids with `id` ticked or unticked. */
export function toggled(set: ReadonlySet<number>, id: number): ReadonlySet<number> {
  const next = new Set(set);
  if (!next.delete(id)) next.add(id);
  return next;
}
