import { existsSync, readdirSync, readFileSync, realpathSync, statSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// Dev: run the panel with MIKAN_DEV=1 on 127.0.0.1:2053 and admin path "dev-admin-path-0000".
const devAdminPath = process.env.MIKAN_DEV_ADMIN_PATH ?? "dev-admin-path-0000";

// The sections of the dictionaries the subscription page and the Mini App read. They are
// 5% of the text, and the page should not download the rest: add a section here when
// sub/ (or what it imports) starts using one (`pnpm dev` warns about a missing key).
const SUB_SECTIONS = ["common", "states", "sub", "time", "units"];

/** virtual:i18n-sub-ru / -en: the dictionary cut down to SUB_SECTIONS. */
function subDictionaries(): Plugin {
  const prefix = "virtual:i18n-sub-";
  return {
    name: "mikan-i18n-sub",
    resolveId: (id) => (id.startsWith(prefix) ? `\0${id}` : undefined),
    load(id) {
      if (!id.startsWith(`\0${prefix}`)) return undefined;
      const file = fileURLToPath(new URL(`./src/i18n/${id.slice(prefix.length + 1)}.json`, import.meta.url));
      this.addWatchFile(file);
      const all = JSON.parse(readFileSync(file, "utf8")) as Record<string, unknown>;
      const part = Object.fromEntries(SUB_SECTIONS.map((s) => [s, all[s]]));
      return `export default ${JSON.stringify(part)};`;
    },
  };
}

/**
 * Preloads the text font's faces: the browser finds them only after the CSS is parsed, and
 * until then (a phone on a slow network) the page is shown in the system font and then
 * jumps. Vite does not rewrite the hashed names in a hand-written <link>, so they are
 * taken from the finished bundle.
 */
function preloadFonts(files: string[]): Plugin {
  return {
    name: "mikan-preload-fonts",
    transformIndexHtml: {
      order: "post",
      handler: (_html, ctx) =>
        Object.keys(ctx.bundle ?? {})
          .filter((f) => files.some((n) => f.includes(n)))
          .map((f) => ({ tag: "link", attrs: { rel: "preload", as: "font", type: "font/woff2", crossorigin: "", href: `./${f}` }, injectTo: "head" as const })),
    },
  };
}

/** The names of license and notice files: LICENSE, LICENSE.md, LICENCE-MIT, COPYING, NOTICE,
 *  ThirdPartyNotices.txt and the like, not license.js or licenses.json. */
const NOTICE_FILE = /^(?:(?:un)?licen[cs]e|copying|copyright|notice|third[-_]?party[-_]?notices)(?:[-_. ].*)?$/i;
const NOT_NOTICE = /\.(?:[cm]?[jt]sx?|json|map|css|html?|d\.ts)$/i;
/** NOTICE and ThirdPartyNotices files credit authors and go with the license, but they are not one. */
const NOTICE_ONLY = /^(?:notice|third[-_]?party[-_]?notices)(?:[-_. ].*)?$/i;
const hasLicense = (files: { name: string }[]) => files.some((f) => !NOTICE_ONLY.test(f.name));

/** The directory of the npm package a module or asset came from, or undefined for our own. */
function packageDir(id: string): string | undefined {
  const file = id.split("?")[0].replaceAll("\\", "/");
  const at = file.lastIndexOf("/node_modules/");
  if (file.startsWith("\0") || at < 0) return undefined;
  const root = file.slice(0, at + "/node_modules/".length);
  const parts = file.slice(root.length).split("/");
  return root + parts.slice(0, parts[0].startsWith("@") ? 2 : 1).join("/");
}

/** Line ends LF, no blank space at the ends of lines or blank lines at the ends of the text. */
function normalize(text: string): string {
  return text.replace(/\r\n?/g, "\n").split("\n").map((l) => l.trimEnd()).join("\n").replace(/^\n+|\n+$/g, "");
}

/**
 * dist/THIRD-PARTY-NOTICES.txt: the license and notice files of every npm package the bundle
 * takes code, styles or fonts from. Their licenses (MIT, ISC, BSD, Apache-2.0, OFL for the
 * fonts) want them to go with every copy: this one goes into the panel with the bundle, the
 * panel serves it next to the pages, and the image carries it in /usr/share/licenses/mikan/.
 * Packages that come with the same files share one copy. A package without a license file (a
 * NOTICE alone is not one) fails the build: put the LICENSE of its repository in
 * licenses/<name>.txt. Vite's build.license leaves NOTICE files out (Apache-2.0 asks for them)
 * and misses styles and fonts a stylesheet pulls in.
 */
function thirdPartyNotices(): Plugin {
  return {
    name: "mikan-third-party-notices",
    apply: "build",
    generateBundle(_, bundle) {
      const dirs = new Set<string>();
      for (const out of Object.values(bundle)) {
        for (const id of out.type === "chunk" ? out.moduleIds : out.originalFileNames) {
          const dir = packageDir(id);
          if (dir) dirs.add(realpathSync(dir));
        }
      }
      // @tailwindcss/vite compiles Tailwind's preflight and utilities into the stylesheet
      // itself, so no module or asset names the package.
      const tailwind = Object.values(bundle).some((o) => o.type === "asset" && o.fileName.endsWith(".css") && String(o.source).includes("tailwindcss v4"));
      if (tailwind) dirs.add(realpathSync(fileURLToPath(new URL("./node_modules/tailwindcss", import.meta.url))));
      const groups = new Map<string, { names: string[]; files: { name: string; text: string }[] }>();
      const missing: string[] = [];
      for (const dir of [...dirs].sort()) {
        const pkg = JSON.parse(readFileSync(`${dir}/package.json`, "utf8")) as { name: string; version: string };
        let files = readdirSync(dir)
          .filter((f) => NOTICE_FILE.test(f) && !NOT_NOTICE.test(f) && statSync(`${dir}/${f}`).isFile())
          .sort()
          .map((f) => ({ name: f, text: normalize(readFileSync(`${dir}/${f}`, "utf8")) }));
        // A package published without its license file: licenses/<name>.txt is the LICENSE of
        // the repository it comes from. Its notices still go with it.
        const own = fileURLToPath(new URL(`./licenses/${pkg.name.replace("/", "+")}.txt`, import.meta.url));
        if (!hasLicense(files) && existsSync(own)) files = [{ name: "LICENSE", text: normalize(readFileSync(own, "utf8")) }, ...files];
        const name = `${pkg.name} ${pkg.version}`;
        if (!hasLicense(files)) {
          missing.push(name);
          continue;
        }
        const key = JSON.stringify(files);
        const group = groups.get(key) ?? { names: [], files };
        group.names.push(name);
        groups.set(key, group);
      }
      if (missing.length > 0) this.error(`no license file in the npm packages ${missing.join(", ")}`);
      const rule = "=".repeat(80);
      const names = [...groups.values()].flatMap((g) => g.names).sort();
      let text = `Third-party notices: mikan, web interface\n${rule}\n\nThe web interface of mikan is built with the npm packages listed below. The\nlicense and notice files that come with each package follow the list;\npackages that come with the same files share one copy of them.\n\n${names.join("\n")}\n`;
      for (const g of groups.values()) {
        text += `\n\n${rule}\n${g.names.join("\n")}\n${rule}\n`;
        for (const f of g.files) text += `${g.files.length > 1 || f.name !== "LICENSE" ? `\n--- ${f.name} ---\n` : ""}\n${f.text}\n`;
      }
      this.emitFile({ type: "asset", fileName: "THIRD-PARTY-NOTICES.txt", source: text });
    },
  };
}

export default defineConfig({
  // Relative asset URLs: the Go server injects <base href="/<secret>/"> at runtime.
  base: "./",
  plugins: [
    react(),
    tailwindcss(),
    subDictionaries(),
    preloadFonts(["onest-latin-wght", "onest-cyrillic-wght"]),
    thirdPartyNotices(),
  ],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // Never inline assets as data: URIs — the CSP only allows fonts and scripts from 'self'.
    assetsInlineLimit: 0,
    rollupOptions: {
      input: { index: "index.html", sub: "sub.html" },
    },
  },
  server: {
    proxy: {
      "/api": {
        target: "http://127.0.0.1:2053",
        rewrite: (p) => `/${devAdminPath}${p}`,
      },
      // The frames of the addons' pages: the panel serves them on its origin, out of the admin path,
      // and tells a frame by the Sec-Fetch headers, which go through as the browser sent them.
      "/_a": { target: "http://127.0.0.1:2053" },
    },
  },
});
