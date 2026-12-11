// What a tariff includes, in its form: the servers, the clients' group, the server groups and
// the gifts; the packages its clients can buy, and the tariff as the buyer reads it.
import { Check, Gift, X } from "lucide-react";
import { errorText } from "../../../api/client";
import { Field, Pill, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes } from "../../../lib/format";
import { packageLine } from "../packages-model";
import { GroupModesField } from "../pools";
import { ChosenServersTree } from "../servers-tree";
import { ClientGroupField } from "./client-group";
import type { TariffEditor } from "./drawer-state";
import { groupLine, previewOf, type Preview } from "./model";

type Props = { ed: TariffEditor };

/** What the tariff includes, the packages a client of it can buy, and its preview. */
export function ContentsSection({ ed }: Props) {
  const { form, set, errors, allPools, allPackages, inbounds, giftable } = ed;
  const { servers, clientGroup } = form;
  return (
    <div className="border-t border-[var(--hairline)] pt-4" role="group" aria-labelledby="t-contents">
      <div className="mb-3">
        <div id="t-contents" className="text-[13px] font-semibold">
          {t("tariffs.contents")}
        </div>
        <div className="text-xs text-[var(--ink-500)]">{t("tariffs.contentsSub")}</div>
      </div>
      <Field label={t("servers.label")} hint={t("servers.hint")} error={errors.servers ?? errors["servers.nodes"] ?? errors["servers.inbounds"]}>
        <Segmented
          label={t("servers.label")}
          value={servers.all ? "all" : "chosen"}
          onChange={(v) => set.servers({ ...servers, all: v === "all" })}
          options={[
            { value: "all", label: t("servers.all") },
            { value: "chosen", label: t("servers.chosen") },
          ]}
        />
        {servers.all ? null : <ChosenServersTree value={servers} onChange={set.servers} />}
      </Field>
      <ClientGroupField value={clientGroup} onChange={set.clientGroup} error={errors.group_id} />
      <PoolsField ed={ed} />
      <GiftsField ed={ed} />
      <BuyableField ed={ed} />
      <TariffPreview {...previewOf(form, { pools: allPools.data, inbounds: inbounds.data, packages: allPackages.data, giftable })} />
    </div>
  );
}

/** How the tariff holds each server group, once the groups load. */
function PoolsField({ ed }: Props) {
  const { form, set, errors, allPools } = ed;
  if (allPools.isPending) {
    return (
      <Field label={t("pools.tariffLimits")}>
        <Skeleton style={{ height: 88 }} />
      </Field>
    );
  }
  if (allPools.isError) {
    return (
      <Field label={t("pools.tariffLimits")}>
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {errorText(allPools.error)}
        </p>
      </Field>
    );
  }
  return allPools.data.length ? (
    <Field label={t("pools.tariffLimits")} hint={`${t("pools.tariffLimitsHint")} ${t("pools.closeHint")}`} error={errors.pools}>
      <GroupModesField groups={allPools.data} value={form.groups} onChange={set.groups} />
    </Field>
  ) : null;
}

/** The packages the tariff gives with every payment: only one that fits what it gives now can be ticked. */
function GiftsField({ ed }: Props) {
  const { form, set, errors, allPools, allPackages, giftable } = ed;
  const { gifts } = form;
  return (
    <Field label={t("tariffs.gifts")} hint={t("tariffs.giftsHint")} error={errors.gifts}>
      {allPackages.isPending ? (
        <Skeleton style={{ height: 44 }} />
      ) : (allPackages.data ?? []).length === 0 ? (
        <p className="text-xs text-[var(--ink-500)]">{t("tariffs.giftsNone")}</p>
      ) : (
        <ul className="row-list rounded-2xl border border-[var(--hairline)] px-3">
          {(allPackages.data ?? []).map((p) => {
            const fits = giftable.includes(p);
            return (
              <li key={p.id}>
                <label className={`flex items-center gap-2 py-2 text-[13px] ${fits ? "" : "text-[var(--ink-400)]"}`}>
                  <input
                    type="checkbox"
                    className="check"
                    checked={fits && gifts.has(p.id)}
                    disabled={!fits}
                    aria-label={t("tariffs.giftOf", { name: p.name })}
                    onChange={(e) => {
                      const next = new Set(gifts);
                      if (e.target.checked) next.add(p.id);
                      else next.delete(p.id);
                      set.gifts(next);
                    }}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="font-medium">{p.name}</span>
                    <span className="block truncate text-xs text-[var(--ink-500)]">{packageLine(p, allPools.data)}</span>
                  </span>
                  {fits ? null : <span className="text-xs">{t("packages.notFit")}</span>}
                </label>
              </li>
            );
          })}
        </ul>
      )}
    </Field>
  );
}

/** The packages a client of the tariff can buy over it. */
function BuyableField({ ed }: Props) {
  const { buyable } = ed;
  return (
    <Field label={t("tariffs.buyable")}>
      {buyable.length ? (
        <ul className="flex flex-wrap gap-1.5">
          {buyable.map((p) => (
            <li key={p.id}>
              <Pill tone="ok">
                {p.name} · {bytes(p.bytes)}
              </Pill>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-[var(--ink-500)]">{t("tariffs.buyableNone")}</p>
      )}
    </Field>
  );
}

/** The tariff as the buyer reads it in the bot and the Mini App: the line of its limits, its
 * server groups (the ones with servers in them), its gifts and the admin's description. */
function TariffPreview({ name, traffic, devices, online, speed, groups, gifts, description }: Preview) {
  const limits = [
    traffic != null ? bytes(traffic) : t("users.unlimited"),
    ...(devices != null ? [t(online ? "deviceMode.shortOnline" : "userDrawer.devicesShort", { n: devices })] : []),
    ...(speed != null ? [t("tariffs.speedShort", { n: speed })] : []),
  ].join(" · ");
  const shown = groups.filter((g) => g.serving);
  return (
    <section className="panel-soft p-4" aria-labelledby="t-preview">
      <div id="t-preview" className="text-[13px] font-semibold">
        {t("tariffs.preview")}
      </div>
      <div className="mb-3 text-xs text-[var(--ink-500)]">{t("tariffs.previewHint")}</div>
      <div className="rounded-2xl border border-[var(--hairline)] bg-[var(--surface)] p-3">
        <div className="text-[13px] font-semibold">{name}</div>
        <div className="text-xs text-[var(--ink-600)]">{limits}</div>
        {shown.length || gifts.length ? (
          <ul className="mt-2 flex flex-col gap-1 text-xs text-[var(--ink-700)]">
            {shown.map((g) => (
              <li key={g.name} className="flex items-center gap-1.5">
                {g.draft.mode === "closed" ? <X size={14} className="shrink-0 text-[var(--ink-400)]" aria-hidden /> : <Check size={14} className="shrink-0 text-[var(--leaf-500)]" aria-hidden />}
                {groupLine(g)}
              </li>
            ))}
            {gifts.map((what, i) => (
              <li key={i} className="flex items-center gap-1.5">
                <Gift size={14} className="shrink-0 text-[var(--mikan-600)]" aria-hidden />
                {t("tariffs.previewGift", { what })}
              </li>
            ))}
          </ul>
        ) : null}
        {description ? <p className="mt-2 whitespace-pre-line text-xs text-[var(--ink-600)]">{description}</p> : null}
      </div>
    </section>
  );
}
