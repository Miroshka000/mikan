// A node profile's form without its screen: its protocols as the form edits them, the one the
// form adds, and what Save sends for each.
import type { NodeProfile, Preset, ProfileItem, ProtocolSchema } from "../../../api/client";
import { normalizeFieldsForSubmit, type FieldValues } from "../inbound/schema-model";

/** The preset and the schema type a protocol starts with where nothing names one. */
const DEFAULT_PRESET = "vless_reality_xhttp";
const DEFAULT_TYPE = "vless";

/** A protocol of the profile as the form edits it. raw: the item it was loaded from, whose other keys Save keeps. */
export type DraftItem = {
  kind: "preset" | "schema";
  preset: string;
  type: string;
  fields: FieldValues;
  port: string;
  displayName: string;
  raw?: ProfileItem;
};

/** The profile's protocols as the form edits them; a new profile, or one without any, starts with the default preset. */
export function draftItems(profile?: NodeProfile): DraftItem[] {
  if (profile && profile.items.length > 0) {
    return profile.items.map((it) => ({
      kind: it.type && !it.preset ? "schema" : "preset",
      preset: it.preset ?? DEFAULT_PRESET,
      type: it.type ?? DEFAULT_TYPE,
      fields: (it.fields ?? {}) as FieldValues,
      port: it.port ?? "",
      displayName: it.display_name ?? "",
      raw: it,
    }));
  }
  return [{ kind: "preset", preset: DEFAULT_PRESET, type: DEFAULT_TYPE, fields: {}, port: "", displayName: "" }];
}

/** The protocol the form adds: the first preset offered, and the first schema type for a switch to a schema. */
export function newDraftItem(presets: Pick<Preset, "id">[], schemas: Pick<ProtocolSchema, "type">[]): DraftItem {
  return { kind: "preset", preset: presets[0]?.id ?? DEFAULT_PRESET, type: schemas[0]?.type ?? DEFAULT_TYPE, fields: {}, port: "", displayName: "" };
}

/**
 * What Save sends for a protocol: the item it was loaded from with the port and the name typed
 * (an empty one removed) and only the keys of its kind; schemas: undefined while they load.
 */
export function itemBody(it: DraftItem, schemas: ProtocolSchema[] | undefined): ProfileItem {
  const base: ProfileItem = { ...(it.raw ?? {}) };
  if (it.port.trim()) base.port = it.port.trim();
  else delete base.port;
  if (it.displayName.trim()) base.display_name = it.displayName.trim();
  else delete base.display_name;
  if (it.kind === "schema") {
    const sch = schemas?.find((s) => s.type === it.type);
    delete base.preset;
    delete base.config;
    base.type = it.type;
    base.fields = sch ? normalizeFieldsForSubmit(sch, it.fields) : it.fields;
  } else {
    delete base.type;
    delete base.fields;
    if (it.preset !== "custom") delete base.config;
    base.preset = it.preset;
  }
  return base;
}
