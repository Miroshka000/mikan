import { EnvHttpProxyAgent, setGlobalDispatcher } from "undici";
import type { Logger } from "./log.ts";
import type { Manifest } from "./manifest.ts";

const PROXIES = ["HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"];

/**
 * Has the global fetch go through the proxy of the environment, which is the only way out of a
 * container: Node by itself does not look at it. The package undici shares its dispatcher with the
 * one in Node through a symbol of both.
 */
export function useProxy(manifest: Manifest, contained: boolean, log: Logger): void {
  if (PROXIES.some((name) => process.env[name])) setGlobalDispatcher(new EnvHttpProxyAgent());
  if (contained && !process.env["HTTPS_PROXY"] && opensHosts(manifest)) {
    log.warn("HTTPS_PROXY is not set: the addon has no way out of its container to the hosts of egress");
  }
}

const opensHosts = ({ egress = [], settings }: Manifest): boolean =>
  egress.length > 0 || Object.values(settings?.properties ?? {}).some((field) => "x-mikan-egress" in field && field["x-mikan-egress"] === true);
