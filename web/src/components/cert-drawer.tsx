// An own TLS certificate (GitHub issue #9) for the panel or a node: the chain and its
// key from files or pasted. The key goes to the panel once and never comes back.
import { useMutation } from "@tanstack/react-query";
import { FileKey2, FileText, ShieldCheck, Upload } from "lucide-react";
import { useEffect, useRef, useState, type Dispatch, type FormEvent, type SetStateAction } from "react";
import { errorText } from "../api/client";
import { t, tMaybe } from "../i18n";
import { fieldErrors, onFormError } from "../lib/fields";
import { dateLong } from "../lib/format";
import { Confirm, Drawer, DrawerFooter } from "./overlay";
import { useToast } from "./toast";
import { Button, Field, Pill } from "./ui";
import { serverNow } from "../lib/now";

export type CertInfo = { names?: string[]; issuer?: string; not_after?: string; trusted?: boolean; error?: string };

/** The chain and the key as pasted or picked; a key loaded from a file shows by the file's name. */
export type PemPair = { cert: string; key: string; certFile: string; keyFile: string };
export const NO_PEM: PemPair = { cert: "", key: "", certFile: "", keyFile: "" };

/** How an own certificate goes in and comes out: the request, and the words of the removal. */
type OwnCert = {
  save: (cert: string, key: string) => Promise<unknown>;
  clear: () => Promise<unknown>;
  clearLabel: string;
  clearText: string;
};

const MAX = 64 << 10;

export function certUntil(iso?: string): string {
  return iso ? dateLong(iso) : "";
}

/** Days left, negative once expired. */
function certDaysLeft(iso?: string): number {
  return iso ? Math.floor((new Date(iso).getTime() - serverNow()) / 86_400_000) : 0;
}

/** Both halves are there: the pair can go to the panel. */
const complete = (p: PemPair) => !!p.cert.trim() && !!p.key.trim();

/** Putting a pair in; a refusal that names a half shows under it (fieldErrors of the mutation's error). */
function useInstall(save: OwnCert["save"], onDone: () => void) {
  const toast = useToast();
  return useMutation({
    mutationFn: (p: PemPair) => save(p.cert, p.key),
    onSuccess: () => {
      toast.ok(t("cert.saved"));
      onDone();
    },
    onError: (e) => {
      onFormError(e, toast);
    },
  });
}

export function CertDrawer({
  open,
  onClose,
  title,
  meta,
  current,
  lead,
  save,
  clear,
  clearLabel,
  clearText,
}: OwnCert & {
  open: boolean;
  onClose: () => void;
  title: string;
  meta?: string;
  current: CertInfo | null;
  lead: string;
}) {
  const [pair, setPair] = useState(NO_PEM);
  const put = useInstall(save, onClose);
  // Empty whenever the drawer opens or shuts: the private key does not stay in state past it,
  // and the refusal of the last attempt is not shown again.
  const { reset: resetPut } = put;
  useEffect(() => {
    setPair(NO_PEM);
    resetPut();
  }, [open, resetPut]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (complete(pair)) put.mutate(pair);
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={title}
      meta={meta}
      footer={
        <DrawerFooter form="cert-form" onCancel={onClose} loading={put.isPending} disabled={!complete(pair)}>
          <ShieldCheck size={16} aria-hidden /> {t("cert.install")}
        </DrawerFooter>
      }
    >
      <p className="pt-5 text-[13px] text-[var(--ink-600)]">{lead}</p>
      <CurrentCert current={current} />
      <form id="cert-form" onSubmit={submit} noValidate className="pt-5">
        <PemFields id="cert" pair={pair} onChange={setPair} errors={fieldErrors(put.error)} />
        <CliHint />
      </form>
      <ClearCert current={current} clear={clear} label={clearLabel} text={clearText} onCleared={onClose} />
    </Drawer>
  );
}

/**
 * An own certificate as a block of a bigger form (a node's Certificate tab): what is in now, the
 * chain and the key, and buttons of its own to put it in or take it out. It has no <form>, which
 * may not sit inside another one; the pair is the caller's state, so it outlives the block (a tab
 * switched away and back) and goes when the caller drops it. id prefixes the fields' ids.
 */
export function OwnCertForm({ id, current, pair, onPair, save, clear, clearLabel, clearText }: OwnCert & { id: string; current: CertInfo | null; pair: PemPair; onPair: Dispatch<SetStateAction<PemPair>> }) {
  const put = useInstall(save, () => onPair(NO_PEM));
  return (
    <>
      <CurrentCert current={current} />
      <div className="pt-5">
        <PemFields id={id} pair={pair} onChange={onPair} errors={fieldErrors(put.error)} />
        <Button size="sm" loading={put.isPending} disabled={!complete(pair)} onClick={() => put.mutate(pair)}>
          <ShieldCheck size={16} aria-hidden /> {t("cert.install")}
        </Button>
        <div className="mt-4">
          <CliHint />
        </div>
      </div>
      <ClearCert current={current} clear={clear} label={clearLabel} text={clearText} />
    </>
  );
}

/** The own certificate in place now, or why it is refused; nothing without one. */
function CurrentCert({ current }: { current: CertInfo | null }) {
  if (!current) return null;
  const left = certDaysLeft(current.not_after);
  return (
    <div className={`panel-soft mt-4 p-3 ${current.error ? "border-[var(--berry-600)]" : ""}`}>
      {current.error ? (
        <p className="text-[13px] text-[var(--berry-600)]" role="alert">
          {tMaybe(`errors.acme.${current.error}`) ?? current.error}
        </p>
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs text-[var(--ink-500)]">{t("cert.now")}</span>
            <span className="flex gap-1.5">
              {current.trusted ? <Pill tone="ok">{t("cert.trusted")}</Pill> : <Pill tone="off">{t("cert.pinned")}</Pill>}
              {left < 14 ? <Pill tone="warn">{t("cert.soon", { n: Math.max(left, 0) })}</Pill> : null}
            </span>
          </div>
          <div className="mono mt-1 truncate text-[13px]">{current.names?.join(", ")}</div>
          <div className="mt-1 text-xs text-[var(--ink-500)]">{t("cert.issued", { issuer: current.issuer || "—", until: certUntil(current.not_after) })}</div>
        </>
      )}
    </div>
  );
}

/** The chain and the key, each pasted or picked from a file (read after an await: the change goes on the pair as it is then). */
function PemFields({ id, pair, onChange, errors }: { id: string; pair: PemPair; onChange: Dispatch<SetStateAction<PemPair>>; errors: Record<string, string> }) {
  return (
    <>
      <PemField
        id={`${id}-chain`}
        label={t("cert.chain")}
        hint={t("cert.chainHint")}
        icon={<FileText size={16} aria-hidden />}
        value={pair.cert}
        file={pair.certFile}
        onChange={(cert, certFile) => onChange((p) => ({ ...p, cert, certFile }))}
        placeholder="-----BEGIN CERTIFICATE-----"
        error={errors.cert}
        accept=".pem,.crt,.cer,.txt"
      />
      <PemField
        id={`${id}-key`}
        label={t("cert.key")}
        hint={t("cert.keyHint")}
        icon={<FileKey2 size={16} aria-hidden />}
        value={pair.key}
        file={pair.keyFile}
        onChange={(key, keyFile) => onChange((p) => ({ ...p, key, keyFile }))}
        placeholder="-----BEGIN PRIVATE KEY-----"
        error={errors.key}
        accept=".pem,.key,.txt"
        secret
      />
    </>
  );
}

/** The command that hands a renewed certificate to the panel from certbot or acme.sh. */
function CliHint() {
  return (
    <>
      <p className="text-xs text-[var(--ink-500)]">{t("cert.cliHint")}</p>
      <code className="mono mt-2 block overflow-x-auto whitespace-pre rounded-xl bg-[var(--ink-50)] p-3 text-[12px]">{t("cert.cliExample")}</code>
    </>
  );
}

/** The button that takes a working own certificate out, asked first. onCleared: what follows, such as closing a drawer. */
function ClearCert({ current, clear, label, text, onCleared }: { current: CertInfo | null; clear: OwnCert["clear"]; label: string; text: string; onCleared?: () => void }) {
  const toast = useToast();
  const [asking, setAsking] = useState(false);
  const drop = useMutation({
    mutationFn: clear,
    onSuccess: () => {
      setAsking(false);
      toast.ok(t("cert.cleared"));
      onCleared?.();
    },
    onError: (e) => toast.error(errorText(e)),
  });
  return (
    <>
      {current && !current.error ? (
        <div className="mt-5 border-t border-[var(--hairline)] pt-4">
          <Button size="sm" variant="danger" onClick={() => setAsking(true)}>
            {label}
          </Button>
        </div>
      ) : null}
      <Confirm open={asking} onOpenChange={setAsking} title={label} text={text} confirm={label} danger loading={drop.isPending} onConfirm={() => drop.mutate()} />
    </>
  );
}

// A PEM file picked or pasted. A key loaded from a file stays out of sight.
function PemField({
  id,
  label,
  hint,
  icon,
  value,
  file,
  onChange,
  placeholder,
  error,
  accept,
  secret,
}: {
  id: string;
  label: string;
  hint: string;
  icon: React.ReactNode;
  value: string;
  file: string;
  onChange: (value: string, file: string) => void;
  placeholder: string;
  error?: string;
  accept: string;
  secret?: boolean;
}) {
  const input = useRef<HTMLInputElement>(null);
  const [tooBig, setTooBig] = useState(false);
  const pick = async (f: File | undefined) => {
    if (!f) return;
    setTooBig(f.size > MAX);
    if (f.size > MAX) return;
    onChange(await f.text(), f.name);
  };
  const shownError = tooBig ? t("cert.tooBig") : error;
  return (
    <Field label={label} htmlFor={id} hint={hint} error={shownError}>
      <div className="flex flex-col gap-2">
        {file && secret ? (
          <div className="panel-soft flex items-center justify-between gap-2 px-3 py-2 text-[13px]">
            <span className="flex min-w-0 items-center gap-2">
              {icon}
              <span className="mono truncate">{file}</span>
            </span>
            <button type="button" className="text-xs font-medium text-[var(--ink-500)] hover:text-[var(--ink-900)]" onClick={() => onChange("", "")}>
              {t("cert.replace")}
            </button>
          </div>
        ) : (
          <textarea
            id={id}
            className="input mono text-[12px]"
            rows={5}
            value={value}
            onChange={(e) => onChange(e.target.value, "")}
            placeholder={placeholder}
            spellCheck={false}
            autoComplete="off"
            aria-invalid={!!shownError}
          />
        )}
        <div>
          <input
            ref={input}
            type="file"
            accept={accept}
            className="hidden"
            onChange={(e) => {
              void pick(e.target.files?.[0]);
              // Emptied, so that the same file picked again (after «Заменить» or an edit by hand) is read again.
              e.target.value = "";
            }}
            aria-hidden
            tabIndex={-1}
          />
          <Button size="sm" onClick={() => input.current?.click()}>
            <Upload size={16} aria-hidden /> {t("cert.pick")}
          </Button>
        </div>
      </div>
    </Field>
  );
}
