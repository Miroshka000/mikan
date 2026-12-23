/** An address as the move's fields save it (serve.MoveAddress checks it): trimmed, in lower case, a pasted "https://" and a trailing "/" taken off. */
export const typedMoveHost = (typed: string) =>
  typed
    .trim()
    .replace(/^https:\/\//i, "")
    .replace(/\/+$/, "")
    .toLowerCase();

/** The host of the links handed out now, with their port unless it is 443: what the new address is when the apps should come to the links' own. "" without an address. */
export function linksHost(subBase: string): string {
  try {
    return subBase ? new URL(subBase).host : "";
  } catch {
    return "";
  }
}

/**
 * Where the links lead at the address typed, as the panel builds them (serve.MoveBase): https,
 * its host, its port or else the links' own, and the links' secret path, hidden here. "" when
 * nothing is typed or the links have no address.
 */
export function movedLinks(subBase: string, typed: string): string {
  const value = typedMoveHost(typed);
  let base: URL;
  try {
    base = new URL(subBase);
  } catch {
    return "";
  }
  if (!value) return "";
  let host = value;
  let port = "";
  const bracketed = /^\[([^\]]+)\](?::(\d*))?$/.exec(value);
  const parts = value.split(":");
  if (bracketed) {
    host = bracketed[1] ?? "";
    port = bracketed[2] ?? "";
  } else if (parts.length === 2) {
    host = parts[0] ?? "";
    port = parts[1] ?? "";
  }
  port ||= base.port;
  const addr = host.includes(":") ? `[${host}]` : host;
  return `https://${addr}${port && port !== "443" ? `:${port}` : ""}/…`;
}
