import { Copy } from "lucide-react";
import { t } from "../../i18n";
import { useCopy } from "../../lib/copy";

/** The address for the notifications of a payment method, to paste in the provider's dashboard; `none` says why there is not one. */
export function PaymentWebhook({ url, none = t("payments.webhookNoHost") }: { url: string; none?: string }) {
  const copy = useCopy();
  if (!url) return <p className="text-xs text-[var(--ink-500)]">{none}</p>;
  return (
    <div>
      <div className="mb-1 text-xs text-[var(--ink-500)]">{t("addons.webhook")}</div>
      <div className="link-field">
        <span className="mono">{url}</span>
        <button type="button" className="icon-btn" onClick={() => void copy(url, t("payments.webhookCopied"))} aria-label={t("payments.copyWebhook")}>
          <Copy size={18} aria-hidden />
        </button>
      </div>
    </div>
  );
}
