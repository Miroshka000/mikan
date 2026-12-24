// The version an SDK is built for: a panel release (3.0.0, or 0.5.2.0 before 3.0.0, or 0.4.5 on
// the oldest tags) or a beta of one (3.0.0-rc.1), whose SDK is a pre-release. spec.mjs checks it
// before it writes the spec (build.sh runs spec.mjs first); spec.test.mjs holds it to the table
// of release versions (testdata/versions.json).
export const release = /^\d+\.\d+\.\d+(\.\d+)?(-rc\.\d+)?$/;

// The number the SDK of a release has on npm, which takes three. From 3.0.0 on a release has three
// itself, and npm gets them as they are. Before it a release had four: the last two make npm's third
// (0.5.2.1 is 0.5.201 there, 0.5.3.0 is 0.5.300), a plain version that orders as the panel's
// releases do and that npm update follows; a hyphen would make every version a pre-release to npm.
// A beta keeps its rc after a hyphen, the one place npm's pre-release is meant, and comes before its
// release there as on the panel.
//
// npm never takes a version twice, so two releases must not make one number: 3.0.0.1 would take that
// of 3.0.1, 0.5.2 that of 0.5.2.0, and a fourth number from 100 on that of a later release. 0.0.0 is
// the build that only checks.
export function npmVersion(version) {
  const [numbers, rc] = version.split("-");
  const [major, minor, patch, rev] = numbers.split(".").map(Number);
  const three = rev === undefined;
  if (major >= 3 && !three) {
    throw new Error(`${version}: a release has three numbers from 3.0.0 on, npm would take a fourth for that of a later one`);
  }
  if (major < 3 && three && version !== "0.0.0") {
    throw new Error(`${version}: npm takes releases before 3.0.0 with four numbers only (like 0.5.2.0)`);
  }
  if (rev >= 100) {
    throw new Error(`${version}: npm takes the fourth number into the third, it must be under 100`);
  }
  const npm = [major, minor, three ? patch : patch * 100 + rev].join(".");
  return rc ? `${npm}-${rc}` : npm;
}

// The same on PyPI, which takes a release's numbers as they are; a beta's rc is written the way
// Python versions write a release candidate (3.0.0-rc.1 is 3.0.0rc1), which pip installs only when
// asked for pre-releases.
export function pypiVersion(version) {
  return version.replace("-rc.", "rc");
}
