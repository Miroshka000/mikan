// The tags that release the packages for addons. Go never forgets a version once its tag is
// out, so what is no version of every package stops here, before anything is built.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("addon-build.sh", import.meta.url));

const tags = {
  "sdk/addon-go/v1.0.0": "1.0.0",
  "sdk/addon-go/v1.20.3": "1.20.3",
  "sdk/addon-go/v1.0.0-rc.1": "1.0.0-rc.1",
  "sdk/addon-go/v1.0.0-rc.0": "1.0.0-rc.0",
  // Of the panel, of the contract, and of nothing.
  "v1.0.0": null,
  "addon-spec-3.0": null,
  "1.0.0": null,
  "sdk/addon-go/v": null,
  // No semver, or none that npm and PyPI order alike.
  "sdk/addon-go/v1.0": null,
  "sdk/addon-go/v1.0.0.1": null,
  "sdk/addon-go/v1.01.0": null,
  "sdk/addon-go/v1.0.0-rc.01": null,
  "sdk/addon-go/v1.0.0-beta.1": null,
  "sdk/addon-go/v1.0.0-rc.1+build": null,
  // Another major is another path of the module.
  "sdk/addon-go/v2.0.0": null,
  "sdk/addon-go/v1.0.0\nx": null,
  "sdk/addon-go/v1.0.0 x": null,
};

for (const [tag, version] of Object.entries(tags)) {
  test(`${JSON.stringify(tag)} releases ${version ?? "nothing"}`, () => {
    const { status, stdout, stderr } = spawnSync("sh", [script, "version", tag], { encoding: "utf8" });
    assert.deepEqual([status === 0, stdout], version === null ? [false, ""] : [true, `${version}\n`], stderr);
  });
}
