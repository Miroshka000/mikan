// Public certificates in plain words: why one was not issued and what to do, and the
// "Check the certificate" drawer with a button or a command for every finding.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, CheckCircle2, Copy, Info, LoaderCircle, RefreshCw, ShieldCheck, Stethoscope, XCircle } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { api, errorText, unwrap, type Schemas } from "../api/client";
import { qk } from "../api/hooks";
import { t, tMaybe } from "../i18n";
import { useCopy } from "../lib/copy";
import { dateTime } from "../lib/format";
import { isOwnCertError, orderFailed, ownCertInfo } from "./acme-model";
import { CertDrawer, certUntil } from "./cert-drawer";
import { Drawer } from "./overlay";
import { useToast } from "./toast";
import { Button, ErrorState, Pill, Skeleton } from "./ui";

type Check = Schemas["CertCheck"];
type Report = Schemas["CertReport"];

/** The CA's name for a code of the API ("letsencrypt"). */
export function caName(ca?: string): string {
  switch (ca) {
    case "zerossl":
      return t("certs.caZerossl");
    case "google":
      return t("certs.caGoogle");
    default:
      return t("certs.caLetsencrypt");
  }
}

function when(iso?: string): string {
  return iso ? dateTime(iso) : "";
}

/** The toast after "Get now": why the certificate was not issued, still being ordered, or got. */
function renewToast(toast: { ok: (text: string) => void; error: (text: string) => void }, st: { error?: string; ordering?: boolean } | undefined) {
  if (st?.error) toast.error(tMaybe(`errors.acme.${st.error}`) ?? t("errors.acme.acme_failed"));
  else if (st?.ordering) toast.ok(t("certs.stillRunning"));
  else toast.ok(t("certs.got"));
}

type CertStatus = Schemas["Status"];

/** A certificate of the panel's (its own address, the subscriptions' domain) in one line; none
 * is what the line says without a public or an own one. */
export function certLine(c: CertStatus, none: string): string {
  if (c.kind === "custom") return t("settings.certCustom", { names: (c.names ?? []).join(", "), until: certUntil(c.not_after) });
  if (c.kind === "acme") return t("certs.issued", { ca: caName(c.ca), id: c.identifier, until: when(c.not_after) });
  return none;
}

/** Its mark: an own certificate, a public one, or pending (none yet, the self-signed one). */
export function CertPill({ c, pending }: { c: CertStatus; pending: string }) {
  if (c.kind === "custom") return <Pill tone="ok">{t("settings.certOwn")}</Pill>;
  if (c.kind === "acme") return <Pill tone="ok">{t("settings.certValid")}</Pill>;
  return <Pill tone="warn">{pending}</Pill>;
}

/**
 * Under a certificate's head: how its order goes or why it failed, the attempts, and the
 * buttons to get it now, check it, or put an own one in. renew answers the status the
 * settings keep under field; an order still running is asked about again in 15 s, as is a
 * certificate the server puts back after an own one is removed.
 */
export function CertStatusBlock({ c, field, renew, save, clear, drawer, note, switching, canRenew = true, onUseZeroSSL }: CertStatusProps) {
  const { qc, order, outcome, later } = useCertOrder(field, renew);
  const [own, setOwn] = useState(false);
  const [checking, setChecking] = useState(false);
  const custom = c.kind === "custom";
  const current = ownCertInfo(c);
  return (
    <>
      <OrderState c={c} pending={order.isPending} outcome={outcome} switching={switching} />
      {note ? <p className="mb-3 text-xs text-[var(--ink-500)]">{note}</p> : null}
      <AcmeAttempts attempts={c.attempts} className="mb-3" />
      <div className="flex flex-wrap gap-2">
        {!custom && canRenew ? <RenewButton loading={order.isPending} disabled={order.isPending || c.ordering} retry={orderFailed(c)} onClick={() => order.mutate()} /> : null}
        <Button size="sm" onClick={() => setChecking(true)}>
          <Stethoscope size={16} aria-hidden /> {t("certs.check")}
        </Button>
        <Button size="sm" onClick={() => setOwn(true)}>
          <ShieldCheck size={16} aria-hidden /> {custom ? t("settings.certReplace") : t("settings.certOwnButton")}
        </Button>
      </div>
      <CertCheckDrawer open={checking} onClose={() => setChecking(false)} onUseZeroSSL={onUseZeroSSL} />
      <CertDrawer
        open={own}
        onClose={() => setOwn(false)}
        title={drawer.title}
        meta={drawer.meta}
        lead={drawer.lead}
        current={current}
        save={(cert, key) => save(cert, key).then((v) => qc.setQueryData(qk.settings, v))}
        clear={() =>
          clear().then(() => {
            void qc.invalidateQueries({ queryKey: qk.settings });
            later();
          })
        }
        clearLabel={drawer.clearLabel}
        clearText={drawer.clearText}
      />
    </>
  );
}

type CertStatusProps = {
  c: CertStatus;
  field: "certificate" | "sub_certificate";
  renew: () => Promise<CertStatus>;
  save: (cert: string, key: string) => Promise<Schemas["SettingsView"]>;
  clear: () => Promise<unknown>;
  drawer: { title: string; meta?: string; lead: string; clearLabel: string; clearText: string };
  note?: string;
  switching?: string;
  canRenew?: boolean;
  onUseZeroSSL?: () => void;
};

/** "Get now": the order of the certificate and its outcome, and a read of the settings again in 15 s (later). */
function useCertOrder(field: CertStatusProps["field"], renew: () => Promise<CertStatus>) {
  const qc = useQueryClient();
  const toast = useToast();
  // The outcome of "Get now" shows here, under the button, not only as a toast.
  const [outcome, setOutcome] = useState<OrderOutcome | null>(null);
  const later = () => window.setTimeout(() => void qc.invalidateQueries({ queryKey: qk.settings }), 15_000);
  const order = useMutation({
    mutationFn: renew,
    onMutate: () => setOutcome(null),
    onSuccess: (st) => {
      qc.setQueryData<Schemas["SettingsView"]>(qk.settings, (old) => (old ? { ...old, [field]: st } : old));
      setOutcome(st.ordering ? "running" : st.error ? null : "got");
      if (st.ordering) later();
    },
    onError: (e) => toast.error(errorText(e)),
  });
  return { qc, order, outcome, later };
}

/** What "Get now" got: a certificate, or an order still running. */
type OrderOutcome = "got" | "running";

/**
 * How the certificate's order goes: running, why it failed or the own certificate was refused,
 * what "Get now" got, or the switch to another CA. pending: "Get now" waits for its answer.
 */
function OrderState({ c, pending, outcome, switching }: { c: CertStatus; pending: boolean; outcome: OrderOutcome | null; switching?: string }) {
  if (c.ordering || pending) {
    return (
      <p className="mb-3 flex items-center gap-2 text-[13px] text-[var(--ink-600)]" role="status">
        <LoaderCircle size={16} className="spin" aria-hidden /> {t("certs.ordering")}
      </p>
    );
  }
  if (c.error) {
    return isOwnCertError(c.error) ? (
      <p className="mb-3 text-[13px] text-[var(--berry-600)]" role="alert">
        {tMaybe(`errors.acme.${c.error}`) ?? c.error}
      </p>
    ) : (
      <AcmeProblem code={c.error} detail={c.error_detail} holder={c.holder} retryAt={c.retry_at} host={c.identifier} className="mb-3" />
    );
  }
  if (outcome) {
    return (
      <p className="mb-3 text-[13px] text-[var(--leaf-700)]" role="status">
        {outcome === "got" ? t("certs.got") : t("certs.stillRunning")}
      </p>
    );
  }
  if (!switching) return null;
  return (
    <p className="mb-3 text-[13px] text-[var(--ink-600)]" role="status">
      {switching}
    </p>
  );
}

/** "Get now" for a public certificate, or "Retry" where getting it failed. */
export function RenewButton({ loading, disabled, retry, onClick }: { loading: boolean; disabled?: boolean; retry: boolean; onClick: () => void }) {
  return (
    <Button size="sm" loading={loading} disabled={disabled} onClick={onClick}>
      <RefreshCw size={16} aria-hidden /> {retry ? t("certs.retry") : t("certs.getNow")}
    </Button>
  );
}

/** Why a certificate was not issued: the text for the code, the program on port 80, when the
 * CA lets an order in again, and the CA's own words folded under "More". */
export function AcmeProblem({
  code,
  detail,
  holder,
  retryAt,
  host,
  node,
  className,
}: {
  code: string;
  detail?: string;
  holder?: string;
  retryAt?: string | null;
  /** The address the certificate is for: with it, a web server on port 80 gets the command that lets the check through. */
  host?: string;
  /** The certificate is a node's: the command is for the node's server. */
  node?: boolean;
  className?: string;
}) {
  const text = tMaybe(`errors.acme.${code}`) ?? t("errors.acme.acme_failed");
  // mikan configures nginx and Caddy itself; another program on port 80 it cannot.
  const proxy = host && (code === "port80_busy" || code === "port80_foreign") && (!holder || PROXIES.has(holder.toLowerCase()));
  return (
    <div className={className} role="alert">
      <p className="text-[13px] text-[var(--berry-600)]">{text}</p>
      {holder ? <p className="mt-1 text-xs text-[var(--ink-600)]">{t("certs.holder", { holder })}</p> : null}
      {retryAt ? <p className="mt-1 text-xs text-[var(--ink-600)]">{t("certs.retryAt", { at: when(retryAt) })}</p> : null}
      {proxy ? (
        <>
          <CommandToCopy command={`mikan cert proxy ${host}`} label={t(node ? "certs.proxyOnNode" : "certs.proxyOnServer")} />
          <p className="mt-1 text-xs text-[var(--ink-500)]">{t("certs.proxyNote")}</p>
        </>
      ) : null}
      <Details text={detail ?? (tMaybe(`errors.acme.${code}`) ? "" : code)} />
    </div>
  );
}

/** Web servers on port 80 `mikan cert proxy` adds its rule to (openresty is nginx). */
const PROXIES = new Set(["nginx", "openresty", "caddy"]);

type Attempt = Schemas["Attempt"];

/** The first sentence of a long explanation, for a line of the list. */
function firstSentence(s: string): string {
  const i = s.search(/\.(\s|$)/);
  return i > 0 ? s.slice(0, i) : s;
}

/** The latest orders at the CA, folded: when, where and how each ended, with the CA's own words. */
export function AcmeAttempts({ attempts, className }: { attempts?: Attempt[] | null; className?: string }) {
  if (!attempts?.length) return null;
  return (
    <details className={`text-xs text-[var(--ink-500)] ${className ?? ""}`}>
      <summary className="cursor-pointer font-medium text-[var(--ink-600)]">{t("certs.attempts", { n: attempts.length })}</summary>
      <ol className="mt-2 space-y-2 border-l border-[var(--line)] pl-3">
        {attempts.map((a, i) => (
          <li key={`${a.at}-${i}`}>
            <p className="flex flex-wrap items-center gap-x-1.5">
              {a.error ? <XCircle size={14} className="shrink-0 text-[var(--berry-600)]" aria-hidden /> : <CheckCircle2 size={14} className="shrink-0 text-[var(--leaf-500)]" aria-hidden />}
              <span className="tabular-nums text-[var(--ink-600)]">{when(a.at)}</span>
              <span>· {caName(a.ca)} ·</span>
              <span className={a.error ? "text-[var(--berry-600)]" : "text-[var(--leaf-700)]"}>
                {a.error ? firstSentence(tMaybe(`errors.acme.${a.error}`) ?? a.error) : t("certs.attemptOk")}
              </span>
            </p>
            {a.holder ? <p className="mt-0.5">{t("certs.holder", { holder: a.holder })}</p> : null}
            {a.detail ? <p className="mono mt-0.5 break-all whitespace-pre-wrap">{a.detail}</p> : null}
          </li>
        ))}
      </ol>
    </details>
  );
}

/** Raw words of the CA or the system, folded. */
function Details({ text }: { text?: string }) {
  if (!text) return null;
  return (
    <details className="mt-1 text-xs text-[var(--ink-500)]">
      <summary className="cursor-pointer font-medium text-[var(--ink-600)]">{t("certs.more")}</summary>
      <p className="mono mt-1 break-all whitespace-pre-wrap">{text}</p>
    </details>
  );
}

/** A command to run on a server, with a copy button. */
function CommandToCopy({ command, label }: { command: string; label: string }) {
  const copy = useCopy();
  return (
    <div className="mt-2">
      <p className="mb-1 text-xs text-[var(--ink-500)]">{label}</p>
      <div className="link-field">
        <span className="mono text-xs">{command}</span>
        <button type="button" className="icon-btn" onClick={() => void copy(command, t("certs.copied"))} aria-label={`${t("certs.copy")}: ${command}`}>
          <Copy size={16} aria-hidden />
        </button>
      </div>
    </div>
  );
}

const ICON: Record<string, ReactNode> = {
  ok: <CheckCircle2 size={18} className="shrink-0 text-[var(--leaf-500)]" aria-hidden />,
  info: <Info size={18} className="shrink-0 text-[var(--ink-400)]" aria-hidden />,
  warn: <AlertTriangle size={18} className="shrink-0 text-[var(--mikan-600)]" aria-hidden />,
  fail: <XCircle size={18} className="shrink-0 text-[var(--berry-600)]" aria-hidden />,
};

/** The text of a finding: its code with its parameters, dates in the reader's words. */
function checkText(c: Check): string {
  const p: Record<string, string> = { ...(c.params ?? {}) };
  if (p.until) p.until = certUntil(p.until);
  if (p.ca) p.ca = caName(p.ca);
  if (p.want) p.want = caName(p.want);
  return tMaybe(`certCheck.${c.code}`, p) ?? c.code;
}

/** "Check the certificate": what apps see from outside, with a fix for each problem. */
function CertCheckDrawer({ open, onClose, onUseZeroSSL }: { open: boolean; onClose: () => void; onUseZeroSSL?: () => void }) {
  const run = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/settings/certificate/check")) });
  const { mutate, reset } = run;
  useEffect(() => {
    if (open) mutate();
    else reset();
  }, [open, mutate, reset]);
  const fixes = useCertFixes(() => run.mutate());
  const report: Report | undefined = run.data;

  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={t("certs.checkTitle")}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            {t("common.close")}
          </Button>
          <Button variant="primary" loading={run.isPending} disabled={run.isPending} onClick={() => run.mutate()}>
            <RefreshCw size={16} aria-hidden /> {t("certs.checkAgain")}
          </Button>
        </>
      }
    >
      <p className="pt-5 text-[13px] text-[var(--ink-600)]">{t("certs.checkLead")}</p>
      {run.isPending ? (
        <div className="mt-4 grid gap-2" aria-busy="true" aria-label={t("certs.checkTitle")}>
          {[0, 1, 2, 3, 4].map((i) => (
            <Skeleton key={i} style={{ height: 56 }} />
          ))}
        </div>
      ) : run.isError ? (
        <div className="mt-4">
          <ErrorState title={t("certs.checkFailed")} text={errorText(run.error)} onRetry={() => run.mutate()} />
        </div>
      ) : report ? (
        <CheckReport report={report} fixes={fixes} onClose={onClose} onUseZeroSSL={onUseZeroSSL} />
      ) : null}
    </Drawer>
  );
}

type CertFixes = ReturnType<typeof useCertFixes>;

/**
 * What the fixes of the check do. One that went through has the settings and the nodes fetched
 * again and runs the check again (recheck); asking a node to update fetches the nodes alone.
 */
function useCertFixes(recheck: () => void) {
  const qc = useQueryClient();
  const toast = useToast();
  const after = () => {
    void qc.invalidateQueries({ queryKey: qk.settings });
    void qc.invalidateQueries({ queryKey: qk.nodes });
    recheck();
  };
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/settings/certificate/renew")),
    onSuccess: (st) => {
      renewToast(toast, st);
      after();
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const renewSub = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/settings/sub-certificate/renew")),
    onSuccess: (st) => {
      renewToast(toast, st);
      after();
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const renewNode = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/nodes/{id}/certificate/renew", { params: { path: { id } } })),
    onSuccess: (v) => {
      renewToast(toast, v.acme);
      after();
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const update = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/nodes/{id}/update", { params: { path: { id } } })),
    onSuccess: () => {
      toast.ok(t("certs.updateAsked"));
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
    onError: (e) => toast.error(errorText(e)),
  });
  return { renew, renewSub, renewNode, update };
}

/** The findings of the check: how many failed and warn, then each with its fix. */
function CheckReport({ report, fixes, onClose, onUseZeroSSL }: { report: Report; fixes: CertFixes; onClose: () => void; onUseZeroSSL?: () => void }) {
  const fails = report.checks.filter((c) => c.status === "fail").length;
  const warns = report.checks.filter((c) => c.status === "warn").length;
  return (
    <>
      <div className="mt-4 flex items-center gap-2" role="status">
        {fails + warns === 0 ? <Pill tone="ok">{t("certs.allGood")}</Pill> : <Pill tone={fails ? "bad" : "warn"}>{t("certs.summary", { fail: fails, warn: warns })}</Pill>}
      </div>
      <ul className="row-list mt-3">
        {report.checks.map((c, i) => (
          <CheckRow key={`${c.id}-${c.node_id ?? 0}-${c.params?.port ?? ""}-${c.params?.inbound ?? ""}-${i}`} c={c}>
            <CheckFix c={c} fixes={fixes} onClose={onClose} onUseZeroSSL={onUseZeroSSL} />
          </CheckRow>
        ))}
      </ul>
    </>
  );
}

/** A finding: what was checked and where, what was found, and under it its fix (children) when it has one. */
function CheckRow({ c, children }: { c: Check; children: ReactNode }) {
  return (
    <li className="flex gap-3 py-3">
      <span className="pt-0.5">{ICON[c.status]}</span>
      <div className="min-w-0 flex-1">
        <div className="text-xs text-[var(--ink-500)]">
          {tMaybe(`certCheck.title.${c.id}`) ?? c.id}
          {c.node ? ` · ${t("certs.node", { name: c.node })}` : ""}
          {c.id.startsWith("sub_") && c.params?.domain ? ` · ${c.params.domain}` : ""}
        </div>
        {c.code === "acme_error" || c.code === "node_acme_error" ? (
          <AcmeProblem code={c.params?.error ?? ""} detail={c.detail} holder={c.params?.holder} retryAt={c.params?.retry_at} className="mt-0.5" />
        ) : (
          <>
            <p className="mt-0.5 text-[13px] text-[var(--ink-800)]">{checkText(c)}</p>
            {c.params?.holder ? <p className="mt-1 text-xs text-[var(--ink-600)]">{t("certs.holder", { holder: c.params.holder })}</p> : null}
            <Details text={c.detail} />
          </>
        )}
        {c.fix ? <div className="mt-2 flex flex-wrap gap-2">{children}</div> : null}
      </div>
    </li>
  );
}

/** The fix of a finding: a button that gets a certificate, updates a node or switches to ZeroSSL, or a command to run. */
function CheckFix({ c, fixes, onClose, onUseZeroSSL }: { c: Check; fixes: CertFixes; onClose: () => void; onUseZeroSSL?: () => void }) {
  const f = c.fix;
  if (!f) return null;
  const { renew, renewSub, renewNode, update } = fixes;
  switch (f.action) {
    case "renew":
      return <RenewButton loading={renew.isPending} disabled={renew.isPending} retry={c.status === "fail"} onClick={() => renew.mutate()} />;
    case "renew_sub":
      return <RenewButton loading={renewSub.isPending} disabled={renewSub.isPending} retry={c.status === "fail"} onClick={() => renewSub.mutate()} />;
    case "renew_node":
      return <RenewButton loading={renewNode.isPending && renewNode.variables === f.node_id} disabled={renewNode.isPending} retry={c.status === "fail"} onClick={() => f.node_id && renewNode.mutate(f.node_id)} />;
    case "update_node":
      return (
        <Button size="sm" loading={update.isPending && update.variables === f.node_id} disabled={update.isPending} onClick={() => f.node_id && update.mutate(f.node_id)}>
          {t("certs.updateNode")}
        </Button>
      );
    case "use_zerossl":
      if (!onUseZeroSSL) return null;
      return (
        <Button
          size="sm"
          onClick={() => {
            onClose();
            onUseZeroSSL();
          }}
        >
          {t("certs.useZerossl")}
        </Button>
      );
    case "copy":
      return f.command ? <CommandToCopy command={f.command} label={c.node_id ? t("certs.onNode") : t("certs.onServer")} /> : null;
  }
  return null;
}
