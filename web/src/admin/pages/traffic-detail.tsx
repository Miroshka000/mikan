import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { CardHead, FormActions } from "../../components/layout";
import { Confirm } from "../../components/overlay";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Button, Field, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { commit, useDraft } from "../../lib/draft";
import { utcDay } from "../../lib/format";

type Detail = Schemas["TrafficDetailView"];

const key = ["traffic-detail"] as const;

/** Where the clients go: the nodes sum each subscription's traffic by site, kept a few days. */
export function TrafficDetailCard() {
  const q = useQuery({ queryKey: key, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/traffic-detail", { signal })) });
  if (!q.data) {
    return q.isError ? (
      <section className="card glass">
        <div className="banner err" role="alert">{errorText(q.error)}</div>
      </section>
    ) : (
      <Skeleton style={{ height: 160, borderRadius: 20 }} />
    );
  }
  return (
    <section className="card glass reveal">
      <DetailForm v={q.data} />
      <Collected since={q.data.since} />
    </section>
  );
}

function DetailForm({ v }: { v: Detail }) {
  const qc = useQueryClient();
  const toast = useToast();
  const { draft, setDraft, dirty, reset } = useDraft({ enabled: v.enabled, days: String(v.days) });
  const days = Number(draft.days);
  const bad = !Number.isInteger(days) || days < 1 || days > 90;
  const save = useMutation({
    mutationFn: (sent: typeof draft) => unwrap(api.PUT("/api/v1/traffic-detail", { body: { enabled: sent.enabled, days: Number(sent.days) } })),
    onSuccess: (nv, sent) => {
      qc.setQueryData(key, nv);
      setDraft(commit({ enabled: nv.enabled, days: String(nv.days) }, sent));
      toast.ok(t("filters.saved"));
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!bad) save.mutate(draft);
  };
  return (
    <form onSubmit={submit} noValidate>
      <CardHead title={t("settings.detail.title")} sub={t("settings.detail.sub")} />
      <SwitchRow label={t("settings.detail.on")} sub={t("settings.detail.onSub")} checked={draft.enabled} onChange={(on) => setDraft((d) => ({ ...d, enabled: on }))} />
      <Field label={t("settings.detail.keep")} htmlFor="detail-days" hint={t("settings.detail.keepHint")} error={bad ? t("settings.detail.keepHint") : undefined}>
        <input id="detail-days" className="input max-w-[120px]" inputMode="numeric" value={draft.days} onChange={(e) => setDraft((d) => ({ ...d, days: e.target.value }))} aria-invalid={bad} />
      </Field>
      <FormActions dirty={dirty} saving={save.isPending} onReset={reset} />
    </form>
  );
}

/**
 * What was counted, deleted at once: every subscription's sites, the switch on or off. A node's
 * batch on its way still lands, the count goes on from there.
 */
function Collected({ since }: { since?: string }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const clear = useMutation({
    mutationFn: () => unwrap(api.DELETE("/api/v1/traffic-detail/sites")),
    onSuccess: (nv) => {
      qc.setQueryData(key, nv);
      setConfirm(false);
      toast.ok(t("settings.detail.cleared"));
    },
    onError: (e) => toast.error(errorText(e)),
    // The client cards read the sites anew, a refusal too: it may be of a delete done elsewhere.
    onSettled: () => void qc.invalidateQueries({ queryKey: ["user-sites"] }),
  });
  return (
    <div className="panel-soft mt-4 flex flex-wrap items-center justify-between gap-3 p-3">
      <p className="min-w-0 text-[13px] text-[var(--ink-600)]">{since ? t("settings.detail.since", { date: utcDay(since) }) : t("settings.detail.none")}</p>
      {since ? (
        <Button size="sm" variant="danger" onClick={() => setConfirm(true)}>
          {t("settings.detail.clear")}
        </Button>
      ) : null}
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={t("settings.detail.clearTitle")}
        text={t("settings.detail.clearText")}
        confirm={t("common.delete")}
        danger
        loading={clear.isPending}
        onConfirm={() => clear.mutate()}
      />
    </div>
  );
}
