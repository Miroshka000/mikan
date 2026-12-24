// Takes the programs out of the pages about the SDKs, so that addon-build.sh compiles what an author
// copies from them.
//
//   node sdk/addon-docs.mjs <folder>
//
// A block of code with a title is a file, and a page is one project in each language: sdk.mdx has
// main.go and pages.go of a program and the manifest they all share. A block without a title is a
// piece that needs what is not here, such as a Telegram framework, and stays unchecked.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const docs = fileURLToPath(new URL("../site/src/content/docs/addons-v3/", import.meta.url));
const pages = ["sdk.mdx", "relay.mdx"];
const languages = ["go", "ts", "python"];
const manifestFile = "mikan.addon.json";

/** The files of a page: [language, name, text]. */
export function filesOf(page) {
  const block = /^```(\w+) title="([^"]+)"\r?\n([\s\S]*?)^```\r?$/gm;
  return [...page.matchAll(block)].map(([, language, name, text]) => [language, name, text]);
}

function write(out, page) {
  const files = filesOf(readFileSync(join(docs, page), "utf8"));
  const manifest = files.find(([, name]) => name === manifestFile);
  for (const [language, name, text] of files) {
    if (!languages.includes(language)) continue;
    const dir = join(out, basename(page, ".mdx"), language);
    const file = join(dir, name);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, text);
    if (manifest) writeFileSync(join(dir, manifestFile), manifest[2]);
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [out] = process.argv.slice(2);
  if (!out) throw new Error("usage: node sdk/addon-docs.mjs <folder>");
  for (const page of pages) write(out, page);
}
