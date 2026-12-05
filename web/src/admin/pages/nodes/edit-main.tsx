// The «Основное» tab of a node's settings: its names, labels and own fields, the server it is on,
// whether it serves, and its mode.
import type { ChangeEvent } from "react";
import type { NodeMode } from "../../../api/client";
import { Switch, SwitchRow } from "../../../components/switch";
import { Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { NodeFieldsInputs } from "../custom-fields";
import { CUSTOM_FIELDS, errorsUnder, MODE_OPTIONS, type NodeForm, type TabProps } from "./edit-model";
import { nodeCountry } from "./ipv6-fields";

export function MainTab(p: TabProps) {
  return (
    <>
      <NameFields {...p} />
      <ServerFields {...p} />
      <ModeFields {...p} />
    </>
  );
}

type TextField = "name" | "public_name" | "tags";

function NameFields({ form, edit, errors, start }: TabProps) {
  const text = <K extends TextField>(k: K) => (e: ChangeEvent<HTMLInputElement>) => edit({ [k]: e.target.value } as Pick<NodeForm, K>, k);
  return (
    <>
      <Field label={t("nodes.name")} htmlFor="e-name" hint={t("nodes.nameHint")} error={errors.name}>
        <input id="e-name" className="input" value={form.name} onChange={text("name")} placeholder={t("nodes.namePlaceholderEdit")} maxLength={48} autoComplete="off" aria-invalid={!!errors.name} />
      </Field>
      <Field label={t("nodes.publicName")} htmlFor="e-public-name" hint={t("nodes.publicNameHint")} error={errors.public_name}>
        <input id="e-public-name" className="input" value={form.public_name} onChange={text("public_name")} placeholder={t("nodes.publicNamePlaceholder")} maxLength={80} autoComplete="off" aria-invalid={!!errors.public_name} />
      </Field>
      <Field label={t("tags.label")} htmlFor="e-tags" hint={t("tags.nodeHint")} error={errors.tags}>
        <input id="e-tags" className="input" value={form.tags} onChange={text("tags")} placeholder={t("tags.placeholder")} autoComplete="off" aria-invalid={!!errors.tags} />
      </Field>
      <NodeFieldsInputs
        values={{ ...start.custom_fields, ...form.custom }}
        onChange={(k, v) => edit((f) => ({ custom: { ...f.custom, [k]: v } }), CUSTOM_FIELDS + k)}
        errors={errorsUnder(errors, CUSTOM_FIELDS)}
      />
    </>
  );
}

/** Where the node is: its server's address (the panel's own node is at the panel's), its country, and whether it serves. */
function ServerFields({ form, edit, errors, start, node }: TabProps) {
  return (
    <>
      {node.local ? (
        <p className="mb-4 text-[13px] text-[var(--ink-500)]">{t("nodes.localAddress")}</p>
      ) : (
        <Field label={t("nodes.host")} htmlFor="e-host" hint={t("nodes.hostHint")} error={errors.host}>
          <input id="e-host" className="input mono" value={form.host} onChange={(e) => edit({ host: e.target.value }, "host")} autoComplete="off" aria-invalid={!!errors.host} />
        </Field>
      )}
      {nodeCountry(start).supported ? (
        <Field label={t("nodes.edit.country")} htmlFor="e-country" hint={t("nodes.edit.countryHint")} error={errors.country}>
          <input
            id="e-country"
            className="input mono max-w-[120px]"
            value={form.country}
            maxLength={2}
            onChange={(e) => edit({ country: e.target.value.toUpperCase() }, "country")}
            placeholder="NL"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={!!errors.country}
          />
        </Field>
      ) : null}
      <Field label={t("nodes.serving")} hint={t("nodes.servingHint")}>
        <Switch checked={form.enabled} onChange={(v) => edit({ enabled: v })} label={t("nodes.serving")} />
      </Field>
    </>
  );
}

/** The node's mode, with the defaults it lacks for the automatic one, and whether its servers are in «Авто». */
function ModeFields({ form, edit, errors, start, node }: TabProps) {
  const missing = node.missing_defaults?.length ?? 0;
  return (
    <>
      <div className="dr-sec">
        <Field label={t("nodes.modeLabel")} hint={t(`nodes.modeHint.${form.mode}`)} error={errors.mode}>
          <Segmented<NodeMode>
            label={t("nodes.modeLabel")}
            value={form.mode}
            onChange={(m) => edit({ mode: m, create_defaults: m === "auto" && start.mode !== "auto" && missing > 0 }, "mode")}
            options={MODE_OPTIONS.map((o) => ({ value: o.value, label: t(o.labelKey) }))}
          />
        </Field>
        {form.mode === "auto" && missing > 0 ? (
          <SwitchRow label={t("nodes.createDefaults")} sub={t("nodes.createDefaultsHint", { count: missing })} checked={form.create_defaults} onChange={(v) => edit({ create_defaults: v })} />
        ) : null}
      </div>
      <div className="dr-sec">
        <SwitchRow className="pt-0" label={t("nodes.inAuto")} sub={t("nodes.inAutoHint")} checked={form.in_auto} onChange={(v) => edit({ in_auto: v })} />
      </div>
    </>
  );
}
