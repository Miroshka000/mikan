// A protocol's copy without its screen: the POST of what the copy changes, and the refusals its
// form shows under the fields. Pure, so the tests run in node.
import type { Inbound, Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { destIsIP } from "../../../lib/format";
import { realitySite } from "./add-model";

type CopyBody = Schemas["CopyInboundInputBody"];

/** The copy form as its inputs hold it; node: the one the copy goes to, as copyTargets chose it. */
type CopyForm = { node: number; port: string; dest: string; sni: string };

/**
 * The body of the copy of inbound i: another node, a port typed, and a REALITY site changed
 * with the name clients send for a site by IP; or the error of that name left out. All else is
 * the original's.
 */
export function copyPlan(i: Inbound, f: CopyForm): { body: CopyBody } | { errors: Record<string, string> } {
  const body: CopyBody = {};
  if (f.node !== i.node_id) body.node_id = f.node;
  if (f.port.trim()) body.port = f.port.trim();
  if (i.dest !== undefined && f.dest.trim() && (f.dest.trim() !== i.dest || f.sni.trim() !== (i.server_names?.[0] ?? ""))) {
    if (destIsIP(f.dest) && !f.sni.trim()) return { errors: { server_name: t("inbounds.sniRequired") } };
    Object.assign(body, realitySite(f.dest, f.sni));
  }
  return { body };
}

/**
 * The keys of the refusals the copy form shows under its fields; the others (the template the
 * other node's core refused) go over the form. others: the form shows the node's field;
 * reality: the REALITY site's, with the name for a site by IP.
 */
export function copyErrorPaths({ others, reality, dest }: { others: boolean; reality: boolean; dest: string }): string[] {
  return ["port", ...(others ? ["node_id"] : []), ...(reality ? ["dest", ...(destIsIP(dest) ? ["server_name"] : [])] : [])];
}
