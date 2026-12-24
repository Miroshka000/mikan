# @getmikan/sdk

A typed TypeScript client for the API of the [mikan](https://github.com/Miroshka000/mikan) panel. The types are generated from the panel's own OpenAPI spec with [openapi-typescript](https://openapi-ts.dev/), the calls go through [openapi-fetch](https://openapi-ts.dev/openapi-fetch/) (the pair the admin panel's own web client uses): a path, its method, and the parameters and bodies the API takes, all checked by the compiler.

**Not for addons.** An addon of protocol v3 has no API key: the panel refuses `mk_` from it with 403 `admin_credential_refused`. Take [`@getmikan/addon-sdk`](https://www.npmjs.com/package/@getmikan/addon-sdk) for one. This package is for scripts and services of the panel's admin.

Every stable release of the panel has an SDK of the same number: install the one that matches your panel (Settings → System → Updates shows it). From 3.0.0 on the number on npm is the panel's own. Before it a panel release has four numbers and npm versions have three, so npm's third is the panel's third times 100 plus its fourth: for a panel 0.5.2.1 the SDK is `0.5.201`, for 0.5.3.0 it is `0.5.300`. Name the version exactly, not a range.

## Install

```sh
npm install @getmikan/sdk@<version>
```

It needs Node 18 or later, or any runtime with `fetch`.

## Sign in with an API key

Make a key in the panel: Settings → Security → API → New key. It looks like `mk_...` and is shown once. The client needs the key and the API address as the panel's API page shows it, `https://<panel>:<port>/<secret path>/api/v1`, with nothing after `/api/v1`.

```ts
import { createClient } from "@getmikan/sdk";

const mikan = createClient({
  baseUrl: "https://vpn.example.com:8443/SECRET-PATH/api/v1",
  apiKey: process.env.MIKAN_API_KEY!,
});

const { data, error } = await mikan.GET("/users", {
  params: { query: { state: "active", limit: 10 } },
});
if (error) throw new Error(error.detail);
for (const user of data.items) console.log(user.id, user.name);
```

A request that gets no answer in 30 seconds is aborted with a `TimeoutError`. `timeoutMs` sets the limit of every request of a client (`0`: none), and a call's own `signal` can stop it sooner:

```ts
// A scan of the REALITY sites near the server takes minutes.
const patient = createClient({ baseUrl, apiKey, timeoutMs: 5 * 60_000 });
await patient.POST("/inbounds/scan-targets");
```

Every call gives `{ data, error, response }`: `data` on success, `error` as the problem document of RFC 9457 (`detail` holds the code of the error) on a refusal, and the `response` itself. The types of the API are exported too: `components["schemas"]["UserView"]`, `paths`, `operations`.

A key with "Read" access calls only GET, and the operations marked "session only" (sign-in, keys, balance changes) refuse every key with 403 `session_only`. The API page of the docs has the rest: <https://miroshka000.github.io/mikan/api/>.
