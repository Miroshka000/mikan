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

import { npmVersion, pypiVersion, release } from "./version.mjs";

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
  for (const v of ["3.0.0", "3.0.0-rc.1", "0.5.2.0", "0.4.5", "0.5.2.1-rc.2", "0.0.0"]) {
    assert.ok(release.test(v), v);
  }
  // The betas are -rc.N alone: npm and PyPI get the number of the rc.
  for (const v of table.valid.filter((v) => v.includes("-") && !/-rc\.\d+$/.test(v))) {
    assert.ok(!release.test(v), v);
  }
});

test("a release has one number on npm and one on PyPI", () => {
  for (const [version, npm, pypi] of [
    ["3.0.0-rc.1", "3.0.0-rc.1", "3.0.0rc1"],
    ["3.0.0", "3.0.0", "3.0.0"],
    ["3.10.2", "3.10.2", "3.10.2"],
    ["0.5.3.1", "0.5.301", "0.5.3.1"],
    ["0.5.4.0", "0.5.400", "0.5.4.0"],
    ["0.5.2.1-rc.2", "0.5.201-rc.2", "0.5.2.1rc2"],
    ["0.0.0", "0.0.0", "0.0.0"],
  ]) {
    assert.equal(npmVersion(version), npm);
    assert.equal(pypiVersion(version), pypi);
  }
  for (const version of ["3.0.0.1", "3.0.0.0-rc.1", "0.4.5", "0.0.0-rc.1", "0.5.2.100"]) {
    assert.throws(() => npmVersion(version), Error, version);
  }
});

// build.sh takes the number as the script prints it, and stops where there is none.
test("number.mjs prints the number or fails", () => {
  const number = (...args) =>
    spawnSync(process.execPath, [fileURLToPath(new URL("number.mjs", import.meta.url)), ...args], { encoding: "utf8" });
  assert.equal(number("npm", "0.5.2.1-rc.2").stdout, "0.5.201-rc.2\n");
  assert.equal(number("pypi", "3.0.0-rc.0").stdout, "3.0.0rc0\n");
  for (const args of [["npm", "3.0.0.1"], ["crates", "3.0.0"], ["npm"]]) {
    const refused = number(...args);
    assert.notEqual(refused.status, 0, args.join(" "));
    assert.equal(refused.stdout, "");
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
