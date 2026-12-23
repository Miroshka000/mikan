// The one budget the admin may lower at any time: the traffic of an addon outside.
import { useId, useState, type FormEvent } from "react";
import { useSetAddonEgressLimit } from "../../api/hooks";
import { Card } from "../../components/layout";
import { useToast } from "../../components/toast";
import { Bar, Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { bytes, num } from "../../lib/format";
import { NO_REAUTH, ReauthFields } from "../reauth-fields";
import { limitAsksPassword, limitRefusalOf, readLimit, type EgressLimit, type LimitRefusal } from "./addon-activity-model";

const MiB = 1024 ** 2;

export function EgressLimitCard({ iid, name, limit }: { iid: string; name: string; limit: EgressLimit }) {
  const { mib_per_day: now, tier_mib_per_day: tier, used_bytes: used, lowered_to: left } = limit;
  return (
    <Card title={t("addonActivity.limit.title")} sub={t("addonActivity.limit.sub")}>
      <div className="flex flex-col gap-4 text-[13px]">
        {tier === 0 ? (
          <p className="muted">{t("addonActivity.limit.noHosts")}</p>
        ) : (
          <>
            <div>
              <p className="mb-2">
                {now === 0 ? t("addonActivity.limit.closed") : t("addonActivity.limit.used", { used: bytes(used), limit: bytes(now * MiB) })}
                {left == null ? "" : ` ${t("addonActivity.limit.lowered", { max: num(tier) })}`}
              </p>
              {now === 0 ? null : <Bar pct={Math.min(100, (used / (now * MiB)) * 100)} label={t("addonActivity.limit.title")} />}
            </div>
            {/* A change starts the form anew: what was typed is over. */}
            <LimitForm key={left ?? "tier"} iid={iid} name={name} limit={limit} />
          </>
        )}
      </div>
    </Card>
  );
}

function LimitForm({ iid, name, limit }: { iid: string; name: string; limit: EgressLimit }) {
  const id = useId();
  const toast = useToast();
  const save = useSetAddonEgressLimit(iid);
  const [text, setText] = useState(String(limit.mib_per_day));
  const [isReset, setReset] = useState(false);
  const [reauth, setReauth] = useState(NO_REAUTH);
  const [refusal, setRefusal] = useState<LimitRefusal>({ reauth: {} });
  const typed = readLimit(text, limit);
  const mib = isReset ? null : "mib" in typed ? typed.mib : undefined;
  const withPassword = mib !== undefined && limitAsksPassword(limit, mib);
  const isSame = mib === limit.mib_per_day;
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (mib === undefined || isSame || save.isPending) return;
    setRefusal({ reauth: {} });
    save.mutate(
      { mib_per_day: mib, password: reauth.password || undefined, totp: reauth.totp || undefined },
      {
        onSuccess: () => toast.ok(t("addonActivity.limit.saved", { name })),
        onError: (why) => setRefusal(limitRefusalOf(why)),
        onSettled: save.reset, // forgets the password it sent
      },
    );
  };
  const type = (next: string) => {
    setText(next);
    setReset(false);
    setRefusal({ reauth: {} });
  };
  return (
    <form onSubmit={send} noValidate className="flex flex-col gap-4">
      <Field label={t("addonActivity.limit.label")} htmlFor={`${id}-mib`} hint={t("addonActivity.limit.hint", { max: num(limit.tier_mib_per_day) })} error={refusal.limit ?? (!isReset && "error" in typed ? typed.error : undefined)}>
        <input id={`${id}-mib`} className="input num max-w-[160px]" inputMode="numeric" value={isReset ? String(limit.tier_mib_per_day) : text} disabled={save.isPending} onChange={(e) => type(e.target.value)} />
      </Field>
      {withPassword ? (
        <div>
          <p className="mb-3">{t("addonActivity.limit.reauth")}</p>
          <ReauthFields id={id} reauth={reauth} errors={refusal.reauth} disabled={save.isPending} set={setReauth} />
        </div>
      ) : null}
      {refusal.loose ? (
        <p role="alert" className="text-[var(--berry-600)]">
          {refusal.loose}
        </p>
      ) : null}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" variant="primary" size="sm" loading={save.isPending} disabled={mib === undefined || isSame || (withPassword && reauth.password === "")}>
          {t("addonActivity.limit.save")}
        </Button>
        {limit.lowered_to != null && !isReset ? (
          <Button size="sm" disabled={save.isPending} onClick={() => setReset(true)}>
            {t("addonActivity.limit.restore")}
          </Button>
        ) : null}
      </div>
    </form>
  );
}
