import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, errorText, unwrap } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { bundleSize, SITE_HTML_MAX_BYTES, SiteBundle, textBytes } from "../../../lib/site-builder";
import { pruneImages } from "./images";
import type { EditorStore } from "./store";

export const sitePageKey = ["site-page"] as const;

export type SaveTarget = { everywhere: boolean; max: number; panelHas: boolean; nodes: { id: number; name: string; has: boolean }[] };

/** The site is larger than the panel keeps: its files, or its first page in one file even with no picture inside. */
export class TooLarge extends Error {
  constructor(
    readonly size: number,
    readonly max: number,
    readonly part: "files" | "single" = "files",
  ) {
    super("too large");
  }
}

/** What the error of a save says: the site's size against the panel's limit, or the panel's own word. */
function saveErrorText(e: unknown): string {
  if (!(e instanceof TooLarge)) return errorText(e);
  const kb = (n: number) => Math.ceil(n / 1024);
  return e.part === "single" ? t("siteBuilder.singleTooLarge") : t("siteBuilder.tooLarge", { size: kb(e.size), max: kb(e.max) });
}

/**
 * Makes the site the page of each node, all at once: a node that refuses is named with its
 * reason, and does not keep the others from it.
 */
async function setOnNodes(nodes: SaveTarget["nodes"]): Promise<string[]> {
  const settled = await Promise.allSettled(nodes.map((n) => unwrap(api.PATCH("/api/v1/nodes/{id}", { params: { path: { id: n.id } }, body: { front_page: "custom" } }))));
  return settled.flatMap((r, i) => (r.status === "rejected" ? [`${nodes[i]!.name}: ${errorText(r.reason)}`] : []));
}

/**
 * Saves the site on the canvas: packs its files, keeps them in the panel and, when asked,
 * makes the site the page of the panel and of every node. A node that refuses is named; the
 * rest stay set.
 */
export function useSaveSite(store: EditorStore) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: async (target: SaveTarget) => {
      const editing = store.doc;
      const doc = pruneImages(editing);
      const { files, single, dropped } = await new SiteBundle(doc).build();
      const size = bundleSize(files);
      if (size > target.max) throw new TooLarge(size, target.max);
      // The bundle leaves pictures out of the copy to fit; a page too big without any is the text's.
      const singleSize = textBytes(single);
      if (singleSize > SITE_HTML_MAX_BYTES) throw new TooLarge(singleSize, SITE_HTML_MAX_BYTES, "single");
      await unwrap(api.PUT("/api/v1/settings/site-page", { body: { doc: JSON.stringify(doc), html: single, files } }));
      store.markSaved(editing);
      if (!target.everywhere) return { failed: [], dropped };
      if (!target.panelHas) await unwrap(api.PATCH("/api/v1/settings", { body: { site_template: "custom" } }));
      return { failed: await setOnNodes(target.nodes.filter((n) => !n.has)), dropped };
    },
    onSuccess: ({ failed, dropped }, target) => {
      if (failed.length) toast.error(t("siteBuilder.failedNodes", { names: failed.join("; ") }));
      else toast.ok(target.everywhere ? t("siteBuilder.savedEverywhere") : t("siteBuilder.saved"));
      if (dropped) toast.ok(t("siteBuilder.singleDropped", { n: dropped }));
      for (const key of [sitePageKey, qk.settings, qk.nodes]) void qc.invalidateQueries({ queryKey: key });
    },
    onError: (e) => toast.error(saveErrorText(e)),
  });
}
