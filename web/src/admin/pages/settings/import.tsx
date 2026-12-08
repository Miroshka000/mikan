import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, apiCodeText, errorText, unwrap, type Schemas } from "../../../api/client";
import { useTariffs } from "../../../api/hooks";
import { CardHead, FormActions } from "../../../components/layout";
import { useToast } from "../../../components/toast";
import { Button, Field } from "../../../components/ui";
import { t, type Key } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors, onFormError } from "../../../lib/fields";
import { Select } from "../../../components/select";
import { money } from "../../../lib/format";

type Kind = "marzban" | "pasarguard" | "remnawave" | "3xui";
const KINDS: Kind[] = ["marzban", "pasarguard", "remnawave", "3xui"];
// What the import card reads: the panels, and a sales bot on top of its Remnawave.
type Source = Kind | "bedolaga";
const SOURCES: Source[] = [...KINDS, "bedolaga"];
// Where each panel keeps its subscription links, for the old-links path.
const OLD_PATH: Record<Kind, string> = { marzban: "sub", pasarguard: "sub", remnawave: "api/sub", "3xui": "sub" };
// The token field of each panel that has one: its label and hint.
const TOKEN: Partial<Record<Source, [Key, Key]>> = {
  bedolaga: ["settings.import.botToken", "settings.import.botTokenHint"],
  pasarguard: ["settings.import.apiKey", "settings.import.apiKeyHint"],
  remnawave: ["settings.import.token", "settings.import.tokenHint"],
  "3xui": ["settings.import.xuiToken", "settings.import.xuiTokenHint"],
};

/** The other panel the users come from, and how to sign in to it. */
type SourceForm = { kind: Source; url: string; username: string; password: string; token: string };

/** Users from another panel: a preview first, then the import onto a chosen plan; both run
 * in the background and the card follows them. */
export function ImportCard() {
  const qc = useQueryClient();
  const toast = useToast();
  const tariffs = useTariffs();
  const [src, setSrc] = useState<SourceForm>({ kind: "marzban", url: "", username: "", password: "", token: "" });
  // Grows with every change of the source: what a check is of, without the password and the
  // token in the check's variables or in the state.
  const [revision, setRevision] = useState(0);
  const editSrc = useCallback((f: (s: SourceForm) => SourceForm) => {
    setSrc(f);
    setRevision((n) => n + 1);
  }, []);
  const [tariff, setTariff] = useState<number | "">("");
  const job = useQuery({
    queryKey: ["import-status"],
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/import/status", { signal })),
    refetchInterval: (q) => (busy(q.state.data?.state) ? 1000 : false),
  });
  const st = job.data;
  const running = busy(st?.state);
  // Once an import is over the credentials are not kept, and lists of users are refreshed.
  useEffect(() => {
    if (st?.finished && st.mode === "import") {
      editSrc((s) => ({ ...s, password: "", token: "" }));
      void qc.invalidateQueries({ queryKey: ["users"] });
      void qc.invalidateQueries({ queryKey: ["legacy-links"] });
    }
  }, [st?.finished, st?.mode, qc, editSrc]);
  const body = () => ({ kind: src.kind, url: src.url.trim(), username: src.username.trim(), password: src.password, token: src.token.trim() });
  const started = (s: Schemas["JobState"]) => qc.setQueryData(["import-status"], s);
  // A preview is of the source it was asked for: its revision is kept once the panel took the
  // check, and after the source changes (or while a check is on its way, or when it failed)
  // nothing is brought over until it is checked again.
  const [checkedRevision, setCheckedRevision] = useState(-1);
  const check = useMutation({
    mutationFn: (_revision: number) => unwrap(api.POST("/api/v1/import/preview", { body: body() })),
    onMutate: () => setCheckedRevision(-1),
    onSuccess: (s, checked) => {
      started(s);
      setCheckedRevision(checked);
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const stale = check.isPending || checkedRevision !== revision;
  const run = useMutation({
    mutationFn: () => {
      const { kind, ...rest } = body();
      if (kind === "bedolaga") throw new Error(t("settings.import.checkAgain"));
      return unwrap(api.POST("/api/v1/import", { body: { ...rest, kind, tariff_id: Number(tariff) } }));
    },
    onSuccess: (s) => {
      started(s);
      toast.ok(t("settings.import.started"));
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const cancel = useMutation({ mutationFn: () => unwrap(api.DELETE("/api/v1/import", {})), onSuccess: () => void job.refetch(), onError: (e) => toast.error(errorText(e)) });
  const errors = fieldErrors(run.error);
  const set = (k: keyof typeof src) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => editSrc((s) => ({ ...s, [k]: e.target.value }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    check.mutate(revision);
  };
  const preview = st?.mode === "preview" && st.state === "done" ? st.preview : undefined;
  const report = st?.mode === "import" ? st.report : undefined;
  const botPreview = st?.mode === "preview" && st.state === "done" ? st.bot_preview : undefined;
  const botReport = st?.mode === "import" ? st.bot_report : undefined;
  const bot = src.kind === "bedolaga";
  const runBot = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/import/bot", { body: { kind: "bedolaga", url: src.url.trim(), token: src.token.trim() } })),
    onSuccess: (s) => {
      started(s);
      toast.ok(t("settings.import.started"));
    },
    onError: (e) => toast.error(errorText(e)),
  });
  // Filed links open only once the next card has the old path (and a signing panel's secret).
  const legacy = useQuery({ queryKey: ["legacy-links"], queryFn: ({ signal }) => unwrap(api.GET("/api/v1/import/legacy", { signal })), enabled: !!report?.links });
  const linksOff = !!report?.links && !!legacy.data && !legacyActive(legacy.data);
  const usesPassword = src.kind !== "remnawave" && !bot;
  const token = TOKEN[src.kind];
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.import.title")} sub={t("settings.import.sub")} />
        <Field label={t("settings.import.kind")} htmlFor="imp-kind">
          <Select id="imp-kind" className="input" value={src.kind} onChange={set("kind")} disabled={running}>
            {SOURCES.map((k) => (
              <option key={k} value={k}>
                {t(`settings.import.kinds.${k}`)}
              </option>
            ))}
          </Select>
        </Field>
        {bot ? <div className="banner info mb-3">{t("settings.import.botIntro")}</div> : null}
        <Field label={t("settings.import.url")} htmlFor="imp-url" hint={t(bot ? "settings.import.botUrlHint" : src.kind === "3xui" ? "settings.import.xuiUrlHint" : "settings.import.urlHint")}>
          <input id="imp-url" className="input" value={src.url} onChange={set("url")} placeholder={bot ? "http://127.0.0.1:8080" : src.kind === "3xui" ? "https://panel.example.com:2053/path" : "https://panel.example.com"} autoComplete="off" disabled={running} />
        </Field>
        {usesPassword ? (
          <div className="grid gap-x-3 sm:grid-cols-2">
            <Field label={t("settings.import.username")} htmlFor="imp-user">
              <input id="imp-user" className="input" value={src.username} onChange={set("username")} autoComplete="off" disabled={running} />
            </Field>
            <Field label={t("settings.import.password")} htmlFor="imp-pass">
              <input id="imp-pass" className="input" type="password" value={src.password} onChange={set("password")} autoComplete="new-password" disabled={running} />
            </Field>
          </div>
        ) : null}
        {token ? (
          <Field label={t(token[0])} htmlFor="imp-token" hint={t(token[1])}>
            <input id="imp-token" className="input mono" type="password" value={src.token} onChange={set("token")} autoComplete="off" disabled={running} />
          </Field>
        ) : null}
        {running ? (
          <div className="panel-soft mb-3 flex items-center justify-between gap-3 p-3 text-[13px]" role="status">
            <span>{st?.state === "importing" ? t("settings.import.progress", { done: st.done, total: st.total }) : t("settings.import.fetching")}</span>
            <Button type="button" size="sm" variant="ghost" loading={cancel.isPending} onClick={() => cancel.mutate()}>
              {t("settings.import.cancel")}
            </Button>
          </div>
        ) : (
          <FormActions saving={check.isPending} disabled={!src.url.trim()} label={t("settings.import.check")} />
        )}
        {st?.state === "failed" ? <div className="banner err mt-3" role="alert">{t("settings.import.failed", { error: apiCodeText(st.error ?? "") })}</div> : null}
        {preview ? (
          <div className="panel-soft mt-3 p-3 text-[13px]">
            <div className="font-medium">{t("settings.import.found", { total: preview.total, n: preview.new })}</div>
            <Names label="settings.import.taken" list={preview.taken} />
            {preview.on_hold ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.onHold", { n: preview.on_hold })}</div> : null}
            <Names label="settings.import.noLink" list={preview.no_link} />
            <Names label="settings.import.invalid" list={preview.invalid} bad />
            <div className="banner warn my-2">{t("settings.import.notCarried")}</div>
            <Field label={t("settings.import.tariff")} htmlFor="imp-tariff" hint={t("settings.import.tariffHint")} error={errors.tariff_id}>
              <Select id="imp-tariff" className="input" value={tariff} onChange={(e) => setTariff(e.target.value ? Number(e.target.value) : "")}>
                <option value="">—</option>
                {(tariffs.data ?? []).map((tr) => (
                  <option key={tr.id} value={tr.id}>
                    {tr.name}
                  </option>
                ))}
              </Select>
            </Field>
            {stale ? <div className="mb-2 text-xs text-[var(--berry-600)]">{t("settings.import.checkAgain")}</div> : null}
            <Button type="button" variant="primary" loading={run.isPending} disabled={stale || tariff === "" || preview.new === 0} onClick={() => run.mutate()}>
              {t("settings.import.run", { n: preview.new })}
            </Button>
          </div>
        ) : null}
        {botPreview ? (
          <div className="panel-soft mt-3 p-3 text-[13px]">
            <div className="font-medium">{t("settings.import.botFound", { total: botPreview.accounts, matched: botPreview.matched, links: botPreview.links })}</div>
            <Names label="settings.import.botOwned" list={botPreview.owned} />
            <Names label="settings.import.botUnmatched" list={botPreview.unmatched} bad />
            {botPreview.currency ? (
              <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.botBalances", { n: botPreview.balances, amount: money(botPreview.balance_total, botPreview.currency) })}</div>
            ) : (
              <div className="banner warn my-2">{t("settings.import.botNoCurrency")}</div>
            )}
            {botPreview.carried ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.botCarried", { n: botPreview.carried })}</div> : null}
            <div className="mt-1 mb-2 text-xs text-[var(--ink-500)]">{t("settings.import.botPayments", { n: botPreview.payments })}</div>
            {stale ? <div className="mb-2 text-xs text-[var(--berry-600)]">{t("settings.import.checkAgain")}</div> : null}
            <Button type="button" variant="primary" loading={runBot.isPending} disabled={stale || botPreview.accounts === 0} onClick={() => runBot.mutate()}>
              {t("settings.import.botRun")}
            </Button>
          </div>
        ) : null}
        {botReport ? (
          <div className="panel-soft mt-3 p-3 text-[13px]">
            <div className="font-medium">
              {t("settings.import.botReport", { accounts: botReport.accounts, links: botReport.links, balances: botReport.balances, amount: money(botReport.balance_total, botReport.currency), payments: botReport.payments })}
            </div>
            <Names label="settings.import.botOwned" list={botReport.owned} />
            <Names label="settings.import.botFailed" list={botReport.failed} bad />
          </div>
        ) : null}
        {report ? (
          <div className="panel-soft mt-3 p-3 text-[13px]">
            <div className="font-medium">{t("settings.import.report", { created: report.created, links: report.links })}</div>
            {linksOff ? <div className="banner warn mt-2">{t("settings.import.reportNext")}</div> : null}
            {report.skipped.count ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.skipped", { n: report.skipped.count })}</div> : null}
            <Names label="settings.import.noLink" list={report.no_link} />
            <Names label="settings.import.failedUsers" list={report.failed} bad />
          </div>
        ) : null}
      </form>
    </section>
  );
}

const busy = (s?: string) => s === "fetching" || s === "checking" || s === "importing";

const signedKind = (k: string) => k === "marzban" || k === "pasarguard";

/** The old links open: they have a path, and a signing panel's links a secret. */
const legacyActive = (v: Schemas["LegacyView"]) => v.path !== "" && (!signedKind(v.kind) || v.secret_set);

const legacyForm = (v?: Schemas["LegacyView"]) => ({ path: v?.path ?? "", kind: (v?.kind || "") as Kind | "" });

/** A long list of names: the first ones, and how many there are in all. */
function Names({ label, list, bad }: { label: Key; list: { names: string[]; count: number }; bad?: boolean }) {
  if (!list.count) return null;
  return (
    <div className={`mt-1 text-xs ${bad ? "text-[var(--berry-600)]" : "text-[var(--ink-500)]"}`}>
      {t(label, { n: list.count })}
      <ul className="mt-0.5">
        {list.names.slice(0, 10).map((x) => (
          <li key={x}>{x}</li>
        ))}
        {list.count > 10 ? <li>{t("settings.import.more", { n: list.count - 10 })}</li> : null}
      </ul>
    </div>
  );
}

/** The old panel's links: its path here, and for Marzban and PasarGuard its signing secret. */
export function LegacyLinksCard() {
  const qc = useQueryClient();
  const toast = useToast();
  const q = useQuery({ queryKey: ["legacy-links"], queryFn: ({ signal }) => unwrap(api.GET("/api/v1/import/legacy", { signal })) });
  const v = q.data;
  const { draft, setDraft, dirty, reset } = useDraft(legacyForm(v));
  const [secret, setSecret] = useState("");
  const save = useMutation({
    mutationFn: (body: { path?: string; kind?: Kind | ""; secret?: string }) => unwrap(api.PATCH("/api/v1/import/legacy", { body })),
    onSuccess: (r) => {
      qc.setQueryData(["legacy-links"], r);
      toast.ok(t("settings.import.legacySaved"));
    },
    onError: (e) => {
      onFormError(e, toast);
    },
  });
  const errors = fieldErrors(save.error);
  if (!v) return null;
  const signed = signedKind(draft.kind);
  // Imported clients whose links do not open yet: say what is missing.
  const off = v.links > 0 && !legacyActive(v);
  const suggest = !draft.path && draft.kind ? OLD_PATH[draft.kind] : "";
  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          // The path as the panel keeps it (trimmed); what is typed while it saves stays.
          save.mutate(
            { path: draft.path.trim(), kind: draft.kind, ...(signed && secret ? { secret } : {}) },
            {
              onSuccess: (r) => {
                setDraft(commit(legacyForm(r), draft));
                setSecret(commit("", secret));
              },
            },
          );
        }}
      >
      <CardHead title={t("settings.import.legacy")} sub={t("settings.import.legacySub")} />
      {off ? (
        <div className="banner warn mb-3 flex flex-wrap items-center justify-between gap-2" role="status">
          <span>{t(v.path === "" ? "settings.import.legacyOff" : "settings.import.legacyNoSecret")}</span>
          {suggest ? (
            <Button type="button" size="sm" variant="ghost" onClick={() => setDraft((d) => ({ ...d, path: suggest }))}>
              {t("settings.import.legacyUse", { path: suggest })}
            </Button>
          ) : null}
        </div>
      ) : null}
      <Field label={t("settings.import.legacyKind")} htmlFor="leg-kind">
        <Select id="leg-kind" className="input" value={draft.kind} onChange={(e) => setDraft((d) => ({ ...d, kind: e.target.value as Kind | "", path: d.path || (e.target.value ? OLD_PATH[e.target.value as Kind] : "") }))}>
          <option value="">—</option>
          {KINDS.map((k) => (
            <option key={k} value={k}>
              {t(`settings.import.kinds.${k}`)}
            </option>
          ))}
        </Select>
      </Field>
      <Field label={t("settings.import.legacyPath")} htmlFor="leg-path" hint={t("settings.import.legacyPathHint")} error={errors.path}>
        <input id="leg-path" className="input mono" value={draft.path} onChange={(e) => setDraft((d) => ({ ...d, path: e.target.value }))} placeholder="sub" autoComplete="off" aria-invalid={!!errors.path} />
      </Field>
      {signed ? (
        <Field label={t("settings.import.secret")} htmlFor="leg-secret" hint={v.secret_set ? t("settings.import.secretSet") : t("settings.import.secretHint")}>
          <input id="leg-secret" className="input mono" type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="off" />
        </Field>
      ) : null}
      <FormActions dirty={dirty || !!secret} saving={save.isPending} onReset={reset} note={t("settings.import.legacyCount", { n: v.links })} />
      </form>
    </section>
  );
}
