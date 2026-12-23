/** What the SDK reads of mikan.addon.json; the panel checks it whole. */
export interface Manifest {
  readonly manifest: number;
  readonly ref: string;
  readonly version: string;
  readonly egress?: readonly object[];
  readonly secrets?: Readonly<Record<string, object>>;
  readonly settings?: { readonly properties?: Readonly<Record<string, ManifestField>> };
  readonly contributes?: {
    readonly events?: { readonly subscribe?: readonly string[] };
    readonly ui?: { readonly bundle: string };
  };
}

interface ManifestField {
  readonly "x-mikan-egress"?: boolean;
}

/** Tells whether the addon has something the admin fills in. */
export const hasForm = (manifest: Manifest): boolean => manifest.settings !== undefined || Object.keys(manifest.secrets ?? {}).length > 0;
