// Prints the number the SDK of a panel release has on npm or on PyPI, for build.sh:
//   node sdk/number.mjs npm|pypi <version, like 3.0.0>
import { npmVersion, pypiVersion } from "./version.mjs";

const [registry, version] = process.argv.slice(2);
const number = { npm: npmVersion, pypi: pypiVersion }[registry];
if (!number || !version) {
  console.error("usage: node sdk/number.mjs npm|pypi <version, like 3.0.0>");
  process.exit(2);
}
try {
  console.log(number(version));
} catch (e) {
  console.error(`sdk: ${e.message}`);
  process.exit(1);
}
