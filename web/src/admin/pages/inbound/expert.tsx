// The expert's block of a protocol's form: the protocol's own certificate, and what each client
// format adds to the protocol's entry. Typed only on a node in the expert mode; elsewhere shown.
import type { Inbound } from "../../../api/client";
import { Disclosure } from "../../../components/layout";
import { SwitchRow } from "../../../components/switch";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import type { RawFormats } from "./edit-model";
import type { InboundEditor } from "./edit-state";

type Props = { inbound: Inbound; ed: InboundEditor; nodeIsExpert: boolean };

/** The JSON a client format adds to the entry: its field, its refusal's key, an example. */
const JSON_FORMATS: { key: Exclude<keyof RawFormats, "uri">; label: string; id: string; example: string }[] = [
  { key: "clash", label: "Clash / Mihomo (JSON)", id: "ed-fmt-clash", example: '{"tfo": true}' },
  { key: "singbox", label: "sing-box (JSON)", id: "ed-fmt-sb", example: '{"tcp_fast_open": true}' },
  { key: "xray", label: "Xray (JSON)", id: "ed-fmt-xray", example: '{"mux": {"enabled": false}}' },
];

export function ExpertSection({ inbound, ed, nodeIsExpert }: Props) {
  const { errors } = ed;
  const wrong = !!(errors.cert_pem || errors.key_pem || errors.client_formats || errors["formats.clash"] || errors["formats.singbox"] || errors["formats.xray"]);
  return (
    <Disclosure title={t("inbounds.expertSection")} sub={t("inbounds.expertSectionSub")} open={wrong}>
      {inbound.node_cert || inbound.has_custom_cert || nodeIsExpert ? <CertFields inbound={inbound} ed={ed} nodeIsExpert={nodeIsExpert} /> : null}
      <FormatFields ed={ed} nodeIsExpert={nodeIsExpert} />
    </Disclosure>
  );
}

/** The protocol's own certificate and key: one kept can be dropped; a key typed replaces the kept one. */
function CertFields({ inbound, ed, nodeIsExpert }: Props) {
  const { parts, setParts, errors, clearError } = ed;
  return (
    <div className="mb-4 space-y-2 border-b border-[var(--hairline)] pb-4">
      <div className="text-[13px] font-semibold text-[var(--ink-700)]">{t("inbounds.expertCertTitle")}</div>
      <p className="text-xs text-[var(--ink-500)]">{t("inbounds.expertCertHint")}</p>
      {inbound.has_custom_cert ? <SwitchRow label={t("inbounds.expertCertClear")} checked={parts.clearCert} onChange={setParts.clearCert} /> : null}
      {!parts.clearCert && (nodeIsExpert || inbound.has_custom_cert) ? (
        <>
          <Field label={t("inbounds.expertCertPem")} htmlFor="ed-cert-pem" error={errors.cert_pem}>
            <textarea
              id="ed-cert-pem"
              className="input mono min-h-[84px]"
              value={parts.certPem}
              disabled={!nodeIsExpert}
              onChange={(e) => {
                setParts.certPem(e.target.value);
                clearError("cert_pem");
              }}
              placeholder="-----BEGIN CERTIFICATE-----"
              spellCheck={false}
            />
          </Field>
          <Field label={t("inbounds.expertKeyPem")} htmlFor="ed-key-pem" error={errors.key_pem} hint={inbound.has_custom_cert ? t("inbounds.expertKeyKeepHint") : undefined}>
            <textarea
              id="ed-key-pem"
              className="input mono min-h-[84px]"
              value={parts.keyPem}
              disabled={!nodeIsExpert}
              onChange={(e) => {
                setParts.keyPem(e.target.value);
                clearError("key_pem");
              }}
              placeholder="-----BEGIN PRIVATE KEY-----"
              spellCheck={false}
            />
          </Field>
        </>
      ) : null}
    </div>
  );
}

/** What each client format adds to the entry, and the link's template; the config tab rewriting the template locks them. */
function FormatFields({ ed, nodeIsExpert }: Omit<Props, "inbound">) {
  const { parts, setParts, errors, clearError, configChanged } = ed;
  const locked = configChanged || !nodeIsExpert;
  const edit = (key: keyof RawFormats, errorKey: string) => (e: { target: { value: string } }) => {
    setParts.formats((f) => ({ ...f, [key]: e.target.value }));
    clearError(errorKey);
  };
  return (
    <div className="space-y-2">
      <div className="text-[13px] font-semibold text-[var(--ink-700)]">{t("inbounds.expertFormatsTitle")}</div>
      <p className="text-xs text-[var(--ink-500)]">{t("inbounds.expertFormatsHint")}</p>
      {JSON_FORMATS.map((f) => (
        <Field key={f.key} label={f.label} htmlFor={f.id} error={errors[`formats.${f.key}`]}>
          <textarea id={f.id} className="input mono min-h-[72px]" value={parts.formats[f.key]} disabled={locked} onChange={edit(f.key, `formats.${f.key}`)} placeholder={f.example} spellCheck={false} />
        </Field>
      ))}
      <Field label={t("inbounds.expertFormatsUri")} htmlFor="ed-fmt-uri" hint={t("inbounds.expertFormatsUriHint")} error={errors.client_formats}>
        <input id="ed-fmt-uri" className="input mono" value={parts.formats.uri} disabled={locked} onChange={edit("uri", "client_formats")} placeholder="vless://{uuid}@{server}:{port}?security=tls#{name}" spellCheck={false} autoComplete="off" />
      </Field>
    </div>
  );
}
