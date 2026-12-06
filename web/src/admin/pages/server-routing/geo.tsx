// The geo bases of the rules above the routing's tabs: whether each is on the panel, how big,
// how many names it holds, when it came and why the last download failed, the button that
// downloads both now, and a drawer with where they come from and whether the panel downloads
// them every day. The nodes get the bases from the panel, never from the internet.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Database, RefreshCw, Settings2 } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { ApiError, apiCodeText, errorText, type Schemas } from "../../../api/client";
import { qk, routingActions, useRoutingGeo } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Switch } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { fieldErrors } from "../../../lib/fields";
import { ago, bytes } from "../../../lib/format";

type GeoStatus = Schemas["GeoStatus"];
type GeoBase = Schemas["GeoBase"];

const unixISO = (s: number) => new Date(s * 1000).toISOString();

/** One base in a line: what is loaded and when, or that there is none; the last failure after it. */
function BaseLine({ base }: { base: GeoBase }) {
  const facts = base.loaded
    ? [t(`serverRouting.geo.entries.${base.kind}`, { n: base.entries ?? 0 }), bytes(base.size ?? 0), base.fetched_at ? t("serverRouting.geo.fetched", { ago: ago(unixISO(base.fetched_at)) }) : ""]
    : [t("serverRouting.geo.missing")];
  return (
    <div className="min-w-0 text-[13px]">
      <span className="mono font-semibold text-[var(--ink-900)]">{base.kind}</span>
      <span className="text-[var(--ink-500)]"> · {facts.filter(Boolean).join(" · ")}</span>
      {base.error ? <span className="block text-xs text-[var(--honey-600)]">{t("serverRouting.geo.failed", { error: apiCodeText(base.error) })}</span> : null}
    </div>
  );
}

function useRefreshGeo() {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: () => routingActions.refreshGeo(),
    onSuccess: (s) => {
      qc.setQueryData(qk.routingGeo, s);
      void qc.invalidateQueries({ queryKey: qk.routingGeo });
      const failed = [s.geosite, s.geoip].filter((b) => b.error);
      if (failed.length === 0) toast.ok(t("serverRouting.geo.refreshed"));
      else toast.error(failed.map((b) => `${b.kind}: ${apiCodeText(b.error ?? "")}`).join("; "));
    },
    // Another download under way (409 routing_geo_busy) is said as it is: the status follows it.
    onError: (e) => {
      toast.error(errorText(e));
      if (e instanceof ApiError && e.status === 409) void qc.invalidateQueries({ queryKey: qk.routingGeo });
    },
  });
}

export function GeoBar() {
  const geo = useRoutingGeo();
  const refresh = useRefreshGeo();
  const [setup, setSetup] = useState(false);
  if (geo.isPending) return <Skeleton style={{ height: 64, borderRadius: 20 }} />;
  if (!geo.data) {
    return (
      <div className="banner warn" role="status">
        <Database size={16} className="shrink-0" aria-hidden />
        <span className="min-w-0 flex-1">{t("serverRouting.geo.loadFailed", { error: errorText(geo.error) })}</span>
        <Button size="sm" variant="ghost" loading={geo.isFetching} onClick={() => void geo.refetch()}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }
  const s = geo.data;
  const busy = refresh.isPending || s.refreshing;
  return (
    <section className="card glass rt-geo" aria-label={t("serverRouting.geo.label")}>
      <Database size={18} className="shrink-0 text-[var(--ink-500)]" aria-hidden />
      <div className="flex min-w-0 flex-1 flex-wrap gap-x-6 gap-y-1">
        <BaseLine base={s.geosite} />
        <BaseLine base={s.geoip} />
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <Button size="sm" loading={busy} onClick={() => refresh.mutate()}>
          {busy ? null : <RefreshCw size={16} aria-hidden />} {busy ? t("serverRouting.geo.refreshing") : t("serverRouting.geo.refresh")}
        </Button>
        <button type="button" className="icon-btn" aria-label={t("serverRouting.geo.setup")} title={t("serverRouting.geo.setup")} onClick={() => setSetup(true)}>
          <Settings2 size={16} aria-hidden />
        </button>
      </div>
      <GeoSetupDrawer open={setup} status={s} onClose={() => setSetup(false)} />
    </section>
  );
}

type SetupForm = { geosite: string; geoip: string; auto: boolean };

const setupOf = (s: GeoStatus): SetupForm => ({ geosite: s.geosite.url, geoip: s.geoip.url, auto: s.auto_update });

/** Where the bases come from and whether the panel downloads them every day. */
function GeoSetupDrawer({ open, status, onClose }: { open: boolean; status: GeoStatus; onClose: () => void }) {
  const id = useId();
  const qc = useQueryClient();
  const toast = useToast();
  const [form, setForm] = useState(() => setupOf(status));
  // The form starts from the panel's settings each time it opens (state adjusted while rendering).
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) setForm(setupOf(status));
  }
  const save = useMutation({
    mutationFn: (body: Schemas["GeoConfig"]) => routingActions.configureGeo(body),
    onSuccess: (s) => {
      qc.setQueryData(qk.routingGeo, s);
      toast.ok(t("serverRouting.geo.saved"));
      onClose();
    },
    onError: (e) => {
      if (Object.keys(fieldErrors(e)).length === 0) toast.error(errorText(e));
    },
  });
  const errors = fieldErrors(save.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate({ geosite_url: form.geosite.trim(), geoip_url: form.geoip.trim(), auto_update: form.auto });
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={t("serverRouting.geo.setupTitle")}
      meta={t("serverRouting.geo.setupMeta")}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} className="pt-5" noValidate>
        {(["geosite", "geoip"] as const).map((kind) => (
          <Field key={kind} label={t(`serverRouting.geo.url.${kind}`)} htmlFor={`${id}-${kind}`} hint={t("serverRouting.geo.urlHint")} error={errors[`${kind}_url`]}>
            <input id={`${id}-${kind}`} className="input mono" value={form[kind]} onChange={(e) => setForm({ ...form, [kind]: e.target.value })} spellCheck={false} autoComplete="off" maxLength={2048} aria-invalid={!!errors[`${kind}_url`]} />
          </Field>
        ))}
        <div className="switch-row">
          <div className="min-w-0">
            <div className="switch-row-title">{t("serverRouting.geo.auto")}</div>
            <div className="switch-row-sub">{t("serverRouting.geo.autoHint")}</div>
          </div>
          <Switch checked={form.auto} onChange={(v) => setForm({ ...form, auto: v })} label={t("serverRouting.geo.auto")} />
        </div>
      </form>
    </Drawer>
  );
}
