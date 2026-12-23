import assert from "node:assert/strict";
import { execFileSync, execSync } from "node:child_process";
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { test } from "node:test";

const ROOT = join(import.meta.dirname, "..");
const TSC = createRequire(import.meta.url).resolve("typescript/bin/tsc");

/** A program of an author, against the types of the package as they are published. */
const PROGRAM = `
import { defineAddon, Failure, fromRequest, nodeHandler, OPERATIONS, type Ctx, type Event } from "@getmikan/addon-sdk";
const manifest = { manifest: 3, ref: "acme/a", version: "1.0.0", contributes: { events: { subscribe: ["payment.paid"] } } };
async function paid(event: Event<"payment.paid">, ctx: Ctx<{ bonus_days: number }>): Promise<void> {
  const days: number = ctx.settings.bonus_days ?? 7;
  if (event.subject.user === undefined) throw new Failure("no_user", { cause: event.data.amount.minor });
  await ctx.api.users.extendUser(event.subject.user, { days }, { key: "bonus" });
  await ctx.kv.put("last", event.at, { ttl: 60, ifAbsent: true });
}
export const addon = defineAddon<{ bonus_days: number }>(manifest, { events: { "payment.paid": paid } });
console.log(typeof addon.run, typeof nodeHandler, typeof fromRequest, OPERATIONS["get-addon-openapi"].id);
`;

test("the package: what is in it, and a program that uses it", (t) => {
  // Beside the dependencies, so that the package and the program find them.
  const dir = mkdtempSync(join(ROOT, "node_modules", ".package-test-"));
  t.after(() => rmSync(dir, { recursive: true }));
  const at = join(dir, "node_modules", "@getmikan", "addon-sdk");
  mkdirSync(at, { recursive: true });
  const node = (args: string[], cwd: string): string => {
    try {
      return execFileSync(process.execPath, args, { cwd, encoding: "utf8" });
    } catch (err) {
      throw new Error((err as { stdout: string }).stdout, { cause: err });
    }
  };
  node([TSC, "-p", "tsconfig.json", "--outDir", join(at, "dist")], ROOT);
  for (const name of ["package.json", "README.md", "src", "test"]) cpSync(join(ROOT, name), join(at, name), { recursive: true });
  for (const name of ["LICENSE", "NOTICE.md"]) cpSync(join(ROOT, "..", "..", name), join(at, name));

  const [packed] = JSON.parse(execSync("npm pack --dry-run --json --ignore-scripts", { cwd: at, encoding: "utf8" })) as [{ files: { path: string }[] }];
  const files = packed.files.map((f) => f.path).filter((path) => !/^dist\/.*\.(js|d\.ts)$/.test(path));
  assert.deepEqual(files.sort(), ["LICENSE", "NOTICE.md", "README.md", "package.json"]);
  const { scripts, dependencies } = JSON.parse(readFileSync(join(at, "package.json"), "utf8")) as { scripts: object; dependencies: object };
  assert.deepEqual([Object.keys(scripts).sort(), Object.keys(dependencies)], [["build", "test"], ["undici"]]);

  writeFileSync(join(dir, "package.json"), '{"type":"module"}');
  writeFileSync(join(dir, "program.ts"), PROGRAM);
  node([TSC, "--strict", "--exactOptionalPropertyTypes", "--target", "es2023", "--module", "nodenext", "--types", "node", "program.ts"], dir);
  assert.equal(node(["program.js"], dir), "function function function get-addon-openapi\n");
});
