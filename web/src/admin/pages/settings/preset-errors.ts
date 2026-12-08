// Why a change of a security preset failed, as the panel sends it: a code ("bad_front_page"),
// or the error of a protocol's or a node's edit as it prints, "code (field): detail", the
// detail naming what the code is about (what holds the port, say).
import { apiCodeText } from "../../../api/client";
import { tMaybe } from "../../../i18n";

const PRINTED = /^([a-z0-9_]+)(?: \([^)]*\))?(?:: (.+))?$/s;
/** What of mikan's own can hold a port (domain.PortInUseError prints its kind): each has its own text. */
const PORT_HOLDERS = new Set(["relay", "sub", "panel", "node_api", "self_steal", "sni_router"]);

/** The text of key with value in it; none when the text needs a value and there is none. */
function textOf(key: string, value: string | undefined): string | undefined {
  const text = tMaybe(key);
  if (text === undefined || !text.includes("{")) return text;
  return value === undefined ? undefined : tMaybe(key, { value });
}

/** A change's error in words: the API's text of its code, else the preset's own, else the error as it came. */
export function presetErrorText(error: string): string {
  const m = PRINTED.exec(error);
  if (!m) return error;
  const code = m[1]!;
  const detail = m[2];
  if (code === "port_in_use" && detail !== undefined && PORT_HOLDERS.has(detail)) return apiCodeText(`port_${detail}`);
  return textOf(`errors.api.${code}`, detail) ?? textOf(`settings.presets.change.${code}`, undefined) ?? error;
}
