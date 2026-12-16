import type { Env } from "./config.ts";
import type { ProbeResult } from "./context.ts";
import type { Transport } from "./http.ts";

// the addons-v3/proxy docs: the container has no DNS, so the only way out is the egress proxy, and only to
// hosts the admin approved (here the status_url field with x-mikan-egress). Node's global
// fetch ignores HTTPS_PROXY unless NODE_USE_ENV_PROXY=1, which the host sets; Node 23
// does not know that variable at all. Checking it up front turns a silent timeout into
// a readable reason on the admin's «Проверить» button.

const PROBE_TIMEOUT_MS = 5_000;
const MIN_NODE_MAJOR_FOR_ENV_PROXY = 24;

export function egressProblem(env: Env): string | undefined {
  if (!env.HTTPS_PROXY) return "HTTPS_PROXY is not set: no way out of the container";
  if (env.NODE_USE_ENV_PROXY !== "1") return "NODE_USE_ENV_PROXY=1 is not set: fetch would bypass the proxy";
  const major = Number(process.versions.node.split(".")[0]);
  if (major < MIN_NODE_MAJOR_FOR_ENV_PROXY) return `Node ${process.versions.node} ignores NODE_USE_ENV_PROXY`;
  return undefined;
}

export function makeProbe(transport: Transport, env: Env): (url: string) => Promise<ProbeResult> {
  return async (url) => {
    const problem = egressProblem(env);
    if (problem) return { ok: false, detail: problem };
    try {
      const res = await transport({ method: "GET", url, headers: {}, timeoutMs: PROBE_TIMEOUT_MS });
      return { ok: res.status < 400, detail: `HTTP ${res.status}` };
    } catch (err) {
      // A refused CONNECT (host not approved) and a timeout both land here.
      return { ok: false, detail: (err as Error).name };
    }
  };
}
