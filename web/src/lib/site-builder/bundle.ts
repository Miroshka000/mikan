import type { FontFamily, FontFile } from "./fonts";
import type { ImageType, SiteDoc, SiteImage } from "./model";
import { SiteRenderer, type Assets } from "./renderer";
import { Rng } from "./rng";

/** A file of a saved site: its address inside the site, its type and its bytes in base64. */
export type SiteFileType = "text/html" | "font/woff2" | ImageType;
export type SiteFile = { path: string; type: SiteFileType; data: string };

const EXT: Record<string, string> = { "image/jpeg": "jpg", "image/png": "png", "image/webp": "webp" };

/** The largest one-file copy the panel keeps, in bytes (internal/frontpage.MaxCustom): it refuses a bigger one with site_html_too_large. */
export const SITE_HTML_MAX_BYTES = 1048576;

const utf8 = new TextEncoder();

/** The size of a text in bytes, as the panel counts it: UTF-8. */
export const textBytes = (text: string): number => utf8.encode(text).byteLength;

/** Bytes as base64, in pieces a browser's btoa can take. */
function base64(bytes: Uint8Array): string {
  let out = "";
  for (let i = 0; i < bytes.length; i += 0x6000) out += String.fromCharCode(...bytes.subarray(i, i + 0x6000));
  return btoa(out);
}
const textBase64 = (text: string) => base64(new TextEncoder().encode(text));

/** How long a font of the panel's may take to come: one that does not stops the save, never hangs it. */
const FONT_TIMEOUT_MS = 30_000;

/** A font the site is set in, fetched from the panel; the fonts of a site come at once. */
async function fontFile(path: string, url: string): Promise<SiteFile> {
  const res = await fetch(url, { signal: AbortSignal.timeout(FONT_TIMEOUT_MS) });
  if (!res.ok) throw new Error(`font ${url}: ${res.status}`);
  return { path, type: "font/woff2", data: base64(new Uint8Array(await res.arrayBuffer())) };
}

/**
 * The files of a site as the panel and its nodes serve them: a page an address, the fonts
 * and the pictures beside them, and a page for an address that is not there. The names of
 * the folders and of the files come from the site's seed, as everything else of it does.
 *
 * `single` is the first page alone, with its pictures inside and no font to fetch: what a
 * server that can hold one file shows (a node's protocol answering a stranger). `dropped` counts
 * the pictures left out of it to keep it within SITE_HTML_MAX_BYTES.
 */
export class SiteBundle {
  private readonly fontDir: string;
  private readonly imageDir: string;
  private readonly tail: string;
  private readonly fonts = new Map<string, string>();

  constructor(private readonly doc: SiteDoc) {
    const r = new Rng("files:" + doc.seed);
    this.fontDir = r.pick(["fonts", "assets/fonts", "static/fonts", "font"]);
    this.imageDir = r.pick(["img", "images", "media", "uploads", "assets/img"]);
    this.tail = Array.from({ length: 6 }, () => "0123456789abcdef"[r.int(0, 15)]).join("");
  }

  private fontPath(family: FontFamily, file: FontFile): string {
    return `${this.fontDir}/${family.id}-${file.script}.${this.tail}.woff2`;
  }

  private imagePath(id: string, image: SiteImage): string {
    const n = Object.keys(this.doc.images).indexOf(id) + 1;
    return `${this.imageDir}/${String(n).padStart(2, "0")}-${this.tail.slice(0, 4)}.${EXT[image.type] ?? "jpg"}`;
  }

  /** The files and the one-file copy; fetches the fonts the site is set in from the panel. */
  async build(): Promise<{ files: SiteFile[]; single: string; dropped: number }> {
    const used = new Set<string>();
    const served: Assets = {
      font: (family, file) => {
        this.fonts.set(this.fontPath(family, file), file.url);
        return "/" + this.fontPath(family, file);
      },
      image: (id, image) => {
        used.add(id);
        return "/" + this.imagePath(id, image);
      },
    };
    const site = new SiteRenderer(this.doc, { assets: served });
    const files: SiteFile[] = this.doc.pages.map((p) => ({ path: p.path === "" ? "index.html" : `${p.path}.html`, type: "text/html", data: textBase64(site.page(p)) }));
    files.push({ path: "404.html", type: "text/html", data: textBase64(site.notFound()) });
    files.push(...(await Promise.all([...this.fonts].map(([path, url]) => fontFile(path, url)))));
    for (const id of used) {
      const image = this.doc.images[id]!;
      files.push({ path: this.imagePath(id, image), type: image.type, data: image.data });
    }
    return { files, ...this.single() };
  }

  /**
   * The first page in one file within SITE_HTML_MAX_BYTES. With every picture inside it is too
   * big when the page has several photos: the pictures then go in in the page's order while the
   * copy fits, and each one left out gives way to its block's own drawing or to none.
   */
  private single(): { single: string; dropped: number } {
    const page = this.doc.pages[0]!;
    const order: string[] = [];
    const kept = new Set<string>();
    let every = true;
    const alone = new SiteRenderer(this.doc, {
      assets: {
        font: () => null,
        image: (id, image) => {
          if (!order.includes(id)) order.push(id);
          return every || kept.has(id) ? `data:${image.type};base64,${image.data}` : null;
        },
      },
    });
    const whole = alone.page(page);
    if (textBytes(whole) <= SITE_HTML_MAX_BYTES) return { single: whole, dropped: 0 };
    every = false;
    let single = alone.page(page);
    for (const id of [...order]) {
      kept.add(id);
      const tried = alone.page(page);
      if (textBytes(tried) <= SITE_HTML_MAX_BYTES) single = tried;
      else kept.delete(id);
    }
    return { single, dropped: order.length - kept.size };
  }
}

/** The size of the saved files as the server counts them: the bytes they decode to. */
export function bundleSize(files: SiteFile[]): number {
  return files.reduce((n, f) => n + Math.floor((f.data.length * 3) / 4), 0);
}
