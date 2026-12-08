// An SDK is built for a panel release or a beta of one (version.mjs, the one check of the
// version build.sh makes, through spec.mjs), never for a version the panel and the installer
// refuse: the pattern is run on their table, testdata/versions.json. CI runs it (ci.yml, job
// sdk):
//   node --test sdk/spec.test.mjs
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, symlinkSync, unlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { release } from "./version.mjs";

const table = JSON.parse(readFileSync(new URL("../testdata/versions.json", import.meta.url), "utf8"));
// A number past 2^64-1 has the shape of a version and names no release: a pattern sees shapes.
const pastU64 = (v) => /\d{20}/.test(v);

test("a version the table refuses is no SDK's version", () => {
  const refused = table.invalid.filter((v) => !pastU64(v));
  assert.ok(refused.length > 20, "the table has its invalid versions");
  for (const v of refused) {
    assert.ok(!release.test(v), `${JSON.stringify(v)} is taken`);
  }
});

test("a release, an older one with three numbers and a beta are", () => {
  for (const v of ["0.5.2.0", "0.4.5", "0.5.2.1-rc.2", "0.0.0"]) {
    assert.ok(release.test(v), v);
  }
  // The betas are -rc.N alone: npm and PyPI get the number of the rc.
  for (const v of table.valid.filter((v) => v.includes("-") && !/-rc\.\d+$/.test(v))) {
    assert.ok(!release.test(v), v);
  }
});

// build.sh runs spec.mjs by the path it has, a link to the checkout's directory included: the
// check of the version and the spec are made however the script is reached. One that does
// nothing there would let any version through, and leave the spec of an earlier build.
test("spec.mjs checks the version and writes the spec through a link", () => {
  const dir = mkdtempSync(join(tmpdir(), "sdk-spec-"));
  const link = join(dir, "sdk");
  try {
    // A junction on Windows, which needs no rights; a symbolic link elsewhere.
    symlinkSync(dirname(fileURLToPath(import.meta.url)), link, "junction");
    const spec = (version, out) => spawnSync(process.execPath, [join(link, "spec.mjs"), version, out], { encoding: "utf8" });
    const refused = spec("0.4.4\n", join(dir, "refused.json"));
    assert.equal(refused.status, 2, refused.stderr);
    assert.ok(!existsSync(join(dir, "refused.json")));
    const out = join(dir, "openapi.json");
    const made = spec("0.5.2.1-rc.17", out);
    assert.equal(made.status, 0, made.stderr);
    assert.equal(JSON.parse(readFileSync(out, "utf8")).info.version, "0.5.2.1-rc.17");
  } finally {
    // The link alone first, never what it leads to: that is the checkout's sdk/.
    try {
      unlinkSync(link);
    } catch (e) {
      if (e.code !== "ENOENT") throw e;
    }
    rmSync(dir, { recursive: true, force: true });
  }
});
