// The payment method an installed adapter of protocol v3 is: the switch that offers it to the buyers,
// why they do not see it, and what the admin takes to the provider's dashboard. Its keys are in the
// form of the settings under it.
import { usePaymentMethods, useSwitchPaymentMethod, useAddonSettings, type PaymentMethod } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { Refusals } from "../../components/refusals";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { ago, dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { FactList, type Fact } from "./addon-install-facts";
import { AddonSettingsCard } from "./addon-settings-v3";
import { canSwitch, failureText, missingOf, standingOf, switchRefusalOf } from "./payment-method-v3-model";
import { PaymentWebhook } from "./payment-webhook";

/** The settings of a payment adapter: its method, then its form, which an enabled method saves only as the provider takes it, and one that is off half filled in too. */
export function PaymentMethodSettings({ iid }: { iid: string }) {
  const methods = usePaymentMethods();
  const method = methods.data?.find((m) => m.iid === iid);
  return (
    <>
      <QueryBoundary query={methods} pending={<Skeleton style={{ height: 160, borderRadius: 16 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
        {() => (method ? <MethodCard key={iid} m={method} /> : null)}
      </QueryBoundary>
      <AddonSettingsCard iid={iid} strict={method?.enabled} partial={method?.enabled === false} />
    </>
  );
}

function MethodCard({ m }: { m: PaymentMethod }) {
  const readOnly = useSupportMode() !== undefined;
  const toast = useToast();
  const settings = useAddonSettings(m.iid).data;
  const change = useSwitchPaymentMethod(m.iid);
  const standing = standingOf(m);
  const missing = missingOf(m, settings);
  const help = localized(m.help, "");
  // What a refusal said of the form is so until the form is saved again.
  const isOfThisForm = change.error !== null && change.variables.rev === settings?.rev;
  const flip = (enabled: boolean) =>
    change.mutate(
      { enabled, rev: settings?.rev },
      {
        onSuccess: () => toast.ok(t(enabled ? "paymentMethod.on" : "paymentMethod.offDone", { name: localized(m.name, m.iid) })),
        onError: (e) => {
          const { said } = switchRefusalOf(e, settings);
          if (said) toast.error(said);
        },
      },
    );
  return (
    <Card title={t("paymentMethod.title")} aside={<Pill tone={standing.tone}>{standing.text}</Pill>}>
      <div className="flex flex-col gap-4 text-[13px]">
        <SwitchRow
          label={t("paymentMethod.offer")}
          sub={change.isPending && change.variables.enabled ? t("paymentMethod.asking") : t("paymentMethod.offerSub")}
          checked={m.enabled}
          onChange={flip}
          disabled={readOnly || change.isPending || !canSwitch(m)}
        />
        <div role="status">
          <p>{standing.why}</p>
          {missing.length > 0 ? (
            <p className="break-words">
              {t("paymentMethod.missing")} <bdi>{missing.join(", ")}</bdi>
            </p>
          ) : null}
        </div>
        {isOfThisForm ? <Refusals list={switchRefusalOf(change.error, settings).lines} className="" /> : null}
        {help ? (
          <p className="break-words whitespace-pre-line text-[var(--ink-600)]" dir="auto">
            {help}
          </p>
        ) : null}
        <PaymentWebhook url={m.webhook_url} none={readOnly ? t("paymentMethod.webhookHidden") : undefined} />
        <FactList facts={factsOf(m)} />
      </div>
    </Card>
  );
}

function factsOf({ checkout_hosts, last_error }: PaymentMethod): Fact[] {
  const facts: Fact[] = [[t("paymentMethod.checkoutHosts"), <span className="mono text-xs">{checkout_hosts.join(", ")}</span>]];
  if (last_error) {
    facts.push([
      t("paymentMethod.lastError"),
      <>
        <bdi>{failureText(last_error)}</bdi> <span className="text-[var(--ink-500)]" title={dateTime(last_error.at)}>{ago(last_error.at)}</span>
      </>,
    ]);
  }
  return facts;
}
