// What an addon of v3 warns the admin of. The words are the addon's: plain text in a frame with its name,
// never a link.
import { Bell } from "lucide-react";
import { useEffect } from "react";
import { codeText, type Schemas } from "../../api/client";
import { useAddonAlerts, useSeeAddonAlerts, useSetAddonAlertsOut } from "../../api/hooks";
import { Card } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { EmptyState, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { dateTime } from "../../lib/format";

type Alert = Schemas["AddonAlertView"];

const TONES = { info: "off", warn: "warn", error: "bad" } as const;

export function AlertsTab({ iid, name, readOnly }: { iid: string; name: string; readOnly: boolean }) {
  const alerts = useAddonAlerts(iid);
  return (
    <Card title={t("addonAlerts.title")} sub={t("addonAlerts.sub")}>
      <QueryBoundary query={alerts} pending={<Skeleton style={{ height: 160 }} />}>
        {(view) => (
          <>
            {readOnly ? (
              <p className="muted mb-4 text-[13px]">{t(view.out ? "addonAlerts.outOn" : "addonAlerts.outOff")}</p>
            ) : (
              <>
                <SeeAlerts iid={iid} alerts={view.alerts} />
                <OutSwitch iid={iid} out={view.out} />
              </>
            )}
            <AlertList alerts={view.alerts} name={name} />
          </>
        )}
      </QueryBoundary>
    </Card>
  );
}

/** Tells the panel that what is shown has been seen: those that come later stay unread. */
function SeeAlerts({ iid, alerts }: { iid: string; alerts: readonly Alert[] }) {
  const toast = useToast();
  const { mutate } = useSeeAddonAlerts(iid);
  const upto = alerts.some((a) => !a.seen_at) ? alerts[0]?.id : undefined;
  useEffect(() => {
    if (upto !== undefined) mutate(upto, { onError: (e) => toast.error(codeText(e)) });
  }, [upto, mutate, toast]);
  return null;
}

function OutSwitch({ iid, out }: { iid: string; out: boolean }) {
  const toast = useToast();
  const set = useSetAddonAlertsOut(iid);
  return (
    <SwitchRow
      className="mb-4"
      label={t("addonAlerts.out")}
      sub={t("addonAlerts.outHint")}
      checked={set.isPending ? set.variables : out}
      disabled={set.isPending}
      onChange={(next) => set.mutate(next, { onError: (e) => toast.error(codeText(e)) })}
    />
  );
}

function AlertList({ alerts, name }: { alerts: readonly Alert[]; name: string }) {
  if (alerts.length === 0) return <EmptyState icon={Bell} title={t("addonAlerts.none")} text={t("addonAlerts.noneText")} />;
  return (
    <ul className="flex flex-col gap-3 text-[13px]">
      {alerts.map((a) => (
        <li key={a.id} className="panel-soft p-4">
          <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--ink-500)]">
            <Pill tone={TONES[a.level]}>{t(`addonAlerts.level.${a.level}`)}</Pill>
            <span className="min-w-0 break-words">{t("addonAlerts.says", { name })}</span>
            {a.seen_at ? null : <Pill tone="off">{t("addonAlerts.fresh")}</Pill>}
            <time className="ml-auto" dateTime={a.at}>
              {dateTime(a.at)}
            </time>
          </div>
          {a.hidden ? (
            <p className="muted mt-2">{t("addonAlerts.hidden")}</p>
          ) : (
            <p dir="auto" className="mt-2 break-words whitespace-pre-wrap">
              {a.text}
            </p>
          )}
        </li>
      ))}
    </ul>
  );
}
