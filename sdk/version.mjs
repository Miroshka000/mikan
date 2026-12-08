// The version an SDK is built for: a panel release (0.5.2.0, or 0.4.5 for the older tags
// with three numbers) or a beta of one (0.5.2.1-rc.2), whose SDK is a pre-release. spec.mjs
// checks it before it writes the spec (build.sh runs spec.mjs first); spec.test.mjs holds it
// to the table of release versions (testdata/versions.json).
export const release = /^\d+\.\d+\.\d+(\.\d+)?(-rc\.\d+)?$/;
