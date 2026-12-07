import type { FieldSpec } from "./blocks/block";
import { kindOf } from "./blocks/registry";
import type { Page } from "./model";

/**
 * The pages with every link to the page at `from` sent to `to`: the page's new address, or ""
 * (the first page) for a page removed. A link is a field of kind "page" of a block or of a row
 * of its lists, kept by the page's address: without this a renamed or removed page left its
 * links leading to a page that is not there. `from` is a page's own address, never the first
 * page's "". What no link changes is the same object as before.
 */
export function relinkPages(pages: Page[], from: string, to: string): Page[] {
  if (!from || from === to) return pages;
  return pages.map((p) => {
    const blocks = p.blocks.map((b) => {
      const kind = kindOf(b);
      return kind ? relinkFields(b, kind.fields, from, to) : b;
    });
    return blocks.some((b, i) => b !== p.blocks[i]) ? { ...p, blocks } : p;
  });
}

/** One block (or a row of its list) by the fields its kind declares. */
export function relinkFields<T extends Record<string, unknown>>(value: T, fields: FieldSpec[], from: string, to: string): T {
  let out = value;
  for (const f of fields) {
    const v = value[f.key];
    let next = v;
    if (f.kind === "page" && v === from) next = to;
    else if (f.kind === "items" && Array.isArray(v)) {
      const rows = v.map((row: unknown) => (row && typeof row === "object" ? relinkFields(row as Record<string, unknown>, f.of, from, to) : row));
      if (rows.some((row, i) => row !== v[i])) next = rows;
    }
    if (next !== v) out = { ...out, [f.key]: next };
  }
  return out;
}
