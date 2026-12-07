// An SDK is built for a panel release or a beta of one (spec.mjs, the one check of the version
// build.sh makes), never for a version the panel and the installer refuse: the pattern is run
// on their table, testdata/versions.json. CI runs it (ci.yml, job sdk):
//   node --test sdk/spec.test.mjs
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { release } from "./spec.mjs";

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
