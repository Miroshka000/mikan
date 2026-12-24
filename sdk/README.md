# SDKs

Two sets of packages live here: clients of the panel's API for scripts, and the [packages for addons](#packages-for-addons).

The clients are generated from the panel's OpenAPI spec:

| Language | Package | Generator | Folder |
|---|---|---|---|
| TypeScript | [`@getmikan/sdk`](https://www.npmjs.com/package/@getmikan/sdk) on npm | [openapi-typescript](https://openapi-ts.dev/) types, [openapi-fetch](https://openapi-ts.dev/openapi-fetch/) calls | [typescript](typescript/) |
| Python | [`mikan-sdk`](https://pypi.org/project/mikan-sdk/) on PyPI | [openapi-python-client](https://github.com/openapi-generators/openapi-python-client) | [python](python/) |

The Go SDK comes later. How to use them: <https://miroshka000.github.io/mikan/api/sdk/>.

## Why these generators

- **TypeScript.** The admin panel's own web client is made from the same spec with the same two tools (`web/src/api`, `pnpm api`), so the SDK's types are the ones the admin UI is checked against, with no second toolchain to learn. openapi-typescript and openapi-fetch are maintained by one team, and openapi-fetch is a thin typed layer over `fetch`: no runtime of its own to keep up with the API.
- **Python.** openapi-python-client is a maintained generator that produces a plain, typed package: attrs models, an httpx2 client, a blocking and an asyncio function for every operation, and nothing to install but those two libraries. It is a Python tool, so the build needs no other runtime; OpenAPI Generator, the common alternative, runs on Java.

## How they are made

- `web/src/api/openapi.json` is what the panel exports (`go run ./cmd/mikan openapi`). CI fails a pull request when the file differs from the code, so a change of the API reaches the SDKs in the pull request that makes it.
- `spec.mjs` writes the spec the generators read: the same operations and schemas, without `/api/v1` in the paths (the SDKs take the API address as the panel's API page shows it, with `/api/v1` at its end) and with the release's number as the version.
- `sh sdk/build.sh typescript|python [version]` generates the package, tests it against a stand-in of the panel and packs it into `sdk/dist`. Without a version it is a check build (CI runs it on every pull request); the generated code is never kept in git. TypeScript needs node and pnpm, Python needs Python 3.11 or later and node.
- The Python build runs from `python/requirements.txt`, which pins the generator and its dependencies with hashes. After a change of `python/requirements.in`, regenerate it with the command written there.

## Versions

An SDK has the number of the panel release it is built from. From `3.0.0` on a release has three numbers, and npm and PyPI take the tag as it is; a fourth one npm would take for that of a later release (`3.0.0.1` and `3.0.1` make one number), so the build refuses it. Before `3.0.0` a release had four: PyPI has them as they are (`0.5.2.1`), and npm, whose versions have three, has the third times 100 plus the fourth in the third (`0.5.2.1` is `0.5.201`, `0.5.3.0` is `0.5.300`), a plain version that orders as the releases do. `version.mjs` makes both numbers. Install one exact version, the panel's, not a range.

## Release

`release.yml` builds and publishes both after the release itself is published: a stable tag makes the release versions, a beta tag (`-rc.N`) makes pre-releases (npm `3.0.0-rc.1` under the dist-tag `beta`, PyPI `3.0.0rc1`), which `npm install` and `pip install` without a version do not take. The build job has no secret; the npm and PyPI jobs publish by trusted publishing, npm with the provenance of the run. A failed publish job leaves the release as it is: rerun the failed jobs. A version of a package cannot be taken back or reused, so a bad one is replaced by the next release.

## What the maintainer sets up once

Nothing below is done by the repository; without it the publish jobs fail after the release is out.

1. **npm.** The organization `getmikan` on npm (free for public packages), whose scope holds `@getmikan/sdk`. In the package's settings, a trusted publisher: GitHub Actions, owner `Miroshka000`, repository `mikan`, workflow `release.yml`, no environment, with "Allow npm publish" ticked: the job publishes directly, and without it npm takes only `npm stage publish`, a version waiting for a person to approve it. It can be set up before the first version (npm then shows a placeholder `0.0.0-stage`), and the first publish from the workflow validates it; npm asks for that within two days. Then "Publishing access" → "Require two-factor authentication and disallow bypass 2fa tokens": the workflow is no token, and nothing else publishes. No token is made: one with "Bypass two-factor authentication" is the only kind CI could publish with, and npm takes direct publishing from those away in January 2027.
2. **PyPI.** A pending trusted publisher for the project `mikan-sdk` (pypi.org/manage/account/publishing): owner `Miroshka000`, repository `mikan`, workflow `release.yml`, environment `pypi`. No token is made.
3. **GitHub.** The environment `pypi` (Settings → Environments); GitHub makes an empty one on the first run, and rules such as a required reviewer can be added to it.

## Packages for addons

What an addon of protocol v3 is written with. They work by the session of an installation and the permissions the admin gave it, never by an API key:

| Package | What it is | Folder |
|---|---|---|
| `github.com/Miroshka000/mikan/sdk/addon-go` | the runtime for Go, a module of the standard library alone | [addon-go](addon-go/) |
| `mikan-addon` | the command line tool: `init`, `pack`, `sign`, `publish`, `rotate`, `relay` | [addon-go/cmd/mikan-addon](addon-go/cmd/mikan-addon/) |
| `@getmikan/addon-sdk` on npm | the runtime for TypeScript | [addon-typescript](addon-typescript/) |
| `mikan-addon-sdk` on PyPI | the runtime for Python | [addon-python](addon-python/) |
| `@getmikan/addon-ui` on npm | the bridge and the look of an addon's pages | [addon-ui](addon-ui/) |

Their clients (`zz_*`, `gen/`) are made from `spec/addons` by `spec/addons/cmd/addongen` and are kept in git; CI fails when they differ from the contract.

`addon-build.sh` checks and builds them:

- `sh sdk/addon-build.sh check` runs all the tests: Go with the race detector, TypeScript, Python, the examples, the projects `mikan-addon init` makes, and the programs on the pages of the documentation (`addon-docs.mjs` takes them out). `check go`, `node`, `python`, `templates` and `docs` are its parts.
- `sh sdk/addon-build.sh npm|pypi|cli <version>` makes the packages in `sdk/dist/addon`, `cli` for six platforms, twice, to see that the bytes are the same.
- `sh sdk/addon-build.sh try <version>` installs what those three made as an author does.

It needs Linux; `addon-sdk-build.yml` runs all of it on every pull request, and the tests of `mikan-addon` on macOS and Windows.

### Release

All of them have one version, which has nothing to do with the panel's: `1.0.0`, or `1.0.0-rc.1` for a pre-release (`1.0.0rc1` on PyPI). The tag `sdk/addon-go/v<version>` is the release: a stable one on main, a pre-release on main or dev. Go has the module from that moment and never forgets it, so tag only a commit whose checks are green. `addon-sdk.yml` then runs the same checks and the same build once more, makes a GitHub release with `mikan-addon`, `SHA256SUMS` and the attestation, and publishes to npm (a pre-release under the dist-tag `beta`) and PyPI. A failed job is run again on its own.

- In the commit to be tagged, put the version into the examples: `ARG SDK` of the three `Dockerfile`s, and `package.json` of the TypeScript one.
- A bad version stays where it is: the next one says `retract` in `addon-go/go.mod`, and `npm deprecate` and "yank" on PyPI mark it there.

### What the maintainer sets up once

1. **GitHub.** `refs/tags/sdk/addon-go/v*` in the ruleset "release tags", beside `refs/tags/v*`, before the first tag: who can make this tag can publish the packages.
2. **npm.** A trusted publisher for `@getmikan/addon-sdk` and another for `@getmikan/addon-ui`, as above, with the workflow `addon-sdk.yml`. npm asks for the first publish within two days of that.
3. **PyPI.** A pending trusted publisher for the project `mikan-addon-sdk`: owner `Miroshka000`, repository `mikan`, workflow `addon-sdk.yml`, environment `pypi`. It does not hold the name until the first publish.
