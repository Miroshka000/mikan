// The rules of the XHTTP tab (xhttp.tsx): which tuning older apps cannot connect with, and what
// else changes with the padding's obfuscation, an upload method or the place of the upload data.
// Kept apart from the form, so the rules are tested in node.
import type { XHTTP } from "./xhttp";

/** A short random token for the padding's key: a fixed one would be a mark of its own. */
export function token() {
  const abc = "abcdefghijklmnopqrstuvwxyz";
  const a = new Uint8Array(6);
  crypto.getRandomValues(a);
  return Array.from(a, (x) => abc[x % abc.length]).join("");
}

/** Whether the upload data go in a header or a cookie, where they need a name. */
export const namedPlacement = (p: string | undefined) => p === "header" || p === "cookie";

/** The name the form gives the upload data in a header or a cookie, and shows while there is none. */
export const defaultDataKey = (p: string | undefined) => (p === "header" ? "X-Data" : "x_data");

/** Whether only recent apps connect with the tuning: the form warns then. */
export function strongTuning(x: XHTTP): boolean {
  // A placement other than the default moves things where an older app does not look.
  return (
    x.x_padding_obfs_mode ||
    x.uplink_http_method !== "" ||
    x.client_uplink_http_method !== "" ||
    x.client_uplink_data_placement !== "" ||
    !["", "path"].includes(x.session_placement ?? "") ||
    !["", "path"].includes(x.seq_placement ?? "") ||
    !["", "body"].includes(x.uplink_data_placement ?? "")
  );
}

/** The tuning with the server's or the apps' upload method m: a GET is an upload only in packet-up. */
export function withUploadMethod<K extends "uplink_http_method" | "client_uplink_http_method">(x: XHTTP, k: K, m: XHTTP[K]): XHTTP {
  return { ...x, [k]: m, mode: m === "GET" ? "packet-up" : x.mode };
}

/** The tuning with the server's upload data in place v: header and cookie carry the upload only in packet-up and only under a name. */
export function withDataPlacement(x: XHTTP, v: XHTTP["uplink_data_placement"]): XHTTP {
  const named = namedPlacement(v);
  return {
    ...x,
    uplink_data_placement: v,
    mode: named ? "packet-up" : x.mode,
    uplink_data_key: named && !x.uplink_data_key ? defaultDataKey(v) : x.uplink_data_key,
  };
}

/** The tuning with the apps' upload data in place v, as withDataPlacement; the name they need starts as the server's. */
export function withClientDataPlacement(x: XHTTP, v: XHTTP["client_uplink_data_placement"]): XHTTP {
  const named = namedPlacement(v);
  return {
    ...x,
    client_uplink_data_placement: v,
    mode: named ? "packet-up" : x.mode,
    client_uplink_data_key: named && !x.client_uplink_data_key ? x.uplink_data_key || defaultDataKey(v) : x.client_uplink_data_key,
  };
}

/** The tuning with the padding's obfuscation on or off; turned on without a key, the padding gets a random one. */
export function withObfs(x: XHTTP, on: boolean): XHTTP {
  return { ...x, x_padding_obfs_mode: on, x_padding_key: on && !x.x_padding_key ? token() : x.x_padding_key };
}
