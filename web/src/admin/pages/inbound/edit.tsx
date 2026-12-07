// A protocol's drawer: the main tab of its fields (edit-main.tsx), XHTTP's tuning, and its
// template; the state and the save are useInboundEditor's.
import { RotateCcw } from "lucide-react";
import { useEffect } from "react";
import type { Inbound } from "../../../api/client";
import { useNodes, usePools, usePresets, useSettings } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Button, Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { looseErrors } from "../../../lib/fields";
import { useWarp } from "../node-warp";
import { MainTab, type MainReads } from "./edit-main";
import { editErrorPaths, expertShown } from "./edit-model";
import { useInboundEditor, type InboundEditor } from "./edit-state";
import { Editor, ValidateResult, preloadEditor } from "./shared";
import { XhttpTuning } from "./xhttp";

export function EditDrawer({ inbound, onClose }: { inbound: Inbound | null; onClose: () => void }) {
  const ed = useInboundEditor(inbound, onClose);
  const reads = useMainReads(inbound, ed.form.outbound);
  // The config tab is a click away: have its editor on the way once the drawer has settled.
  useEffect(() => {
    if (!inbound) return;
    const id = window.setTimeout(preloadEditor, 400);
    return () => window.clearTimeout(id);
  }, [inbound]);
  const { errors, tab, save } = ed;
  return (
    <Drawer
      open={!!inbound}
      onOpenChange={(v) => !v && onClose()}
      title={inbound?.sub_name ?? ""}
      meta={
        inbound ? (
          <span>
            {inbound.preset === "custom" ? t("inbounds.customOf", { type: inbound.type }) : inbound.title} · <span className="mono">{inbound.name}</span>
          </span>
        ) : undefined
      }
      footer={
        <DrawerFooter form="edit-inbound" onCancel={onClose} loading={save.isPending && save.variables?.inbound.id === inbound?.id}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="edit-inbound" onSubmit={ed.submit} className="pt-5" noValidate>
        {inbound ? <Refusals list={looseErrors(errors, editErrorPaths(inbound, ed.form, ed.extras, expertShown(inbound, reads.nodeIsExpert)))} /> : null}
        <Segmented
          block
          label={t("inbounds.tabs")}
          value={tab}
          onChange={ed.setTab}
          options={[
            { value: "main", label: t("inbounds.tabMain") },
            ...(inbound?.xhttp ? [{ value: "xhttp" as const, label: t("inbounds.xhttp.tab") }] : []),
            { value: "config", label: t("inbounds.tabConfig") },
          ]}
        />
        {inbound ? (
          <div className="mt-4">
            {ed.templateConflict ? <TemplateConflict inbound={inbound} ed={ed} /> : null}
            {tab === "main" ? (
              <MainTab inbound={inbound} ed={ed} reads={reads} />
            ) : tab === "xhttp" ? (
              <XhttpTuning
                value={ed.form.xhttp}
                onChange={(x) => {
                  ed.set.xhttp(x);
                  ed.clearError("xhttp");
                }}
                error={errors.xhttp}
              />
            ) : (
              <ConfigTab inbound={inbound} ed={ed} />
            )}
          </div>
        ) : null}
      </form>
    </Drawer>
  );
}

/** What the main tab shows beside the protocol, read by the drawer: not again each time the tab comes back. */
function useMainReads(inbound: Inbound | null, outbound: Inbound["outbound"]): MainReads {
  const presets = usePresets();
  const nodes = useNodes();
  const pools = usePools();
  const settings = useSettings();
  // Asking for WARP asks the node: only for the warning of the way out through it.
  const warp = useWarp(inbound?.node_id ?? null, !!inbound && outbound === "warp");
  const node = nodes.data?.find((n) => n.id === inbound?.node_id);
  return {
    nodes: nodes.data,
    node,
    nodeIsExpert: node?.mode === "expert",
    pools: pools.data,
    fingerprint: settings.data?.client_fingerprint ?? "chrome",
    autoOff: { port: settings.data?.auto_port === false, sni: settings.data?.auto_sni === false },
    warp: warp.data,
    presetName: presets.data?.find((p) => p.id === inbound?.preset)?.sub_name ?? "",
  };
}

/** The template typed over on the config tab while a structured part changed too: the admin keeps one of them. */
function TemplateConflict({ inbound, ed }: { inbound: Inbound; ed: InboundEditor }) {
  return (
    <div className="banner warn mb-4 space-y-2" role="alert">
      <p className="text-[13px]">{t("inbounds.templateConflict")}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" onClick={ed.resetStructuredEdits}>
          {t("inbounds.conflictKeepYaml")}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          onClick={() => {
            ed.editConfig(inbound.config);
            ed.setTab("main");
          }}
        >
          {t("inbounds.conflictKeepForm")}
        </Button>
      </div>
    </div>
  );
}

/** The protocol's template as YAML, its check on the node and the way back to the saved one. */
function ConfigTab({ inbound, ed }: { inbound: Inbound; ed: InboundEditor }) {
  const { form, errors, validate, configChanged, editConfig } = ed;
  return (
    <Field label={t("inbounds.configLabel")} hint={t("inbounds.configHint")} error={errors.config}>
      <Editor value={form.config} onChange={editConfig} invalid={!!errors.config} />
      <div className="mt-2 flex flex-wrap items-center gap-3">
        <Button size="sm" loading={validate.isPending} onClick={() => validate.mutate({ config: form.config, node_id: inbound.node_id, inbound_id: inbound.id, port: form.port.trim() || undefined })}>
          {t("inbounds.validate")}
        </Button>
        <Button size="sm" variant="ghost" disabled={!configChanged} onClick={() => editConfig(inbound.config)}>
          <RotateCcw size={14} aria-hidden /> {t("inbounds.revert")}
        </Button>
        <ValidateResult v={validate} />
      </div>
    </Field>
  );
}
