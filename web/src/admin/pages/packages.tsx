// Traffic packages (GitHub issue #12): extra traffic for the main quota or one server
// group, sold in the bot and the Mini App like tariffs, to every tariff they fit or to the
// chosen ones. The base quota of the period is spent first, then the packages, the soonest
// to expire first.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Archive, Pencil } from "lucide-react";
import { useState, type FormEvent } from "react";
import { api, unwrap, type Inbound, type Schemas } from "../../api/client";
import { onFormError } from "../../lib/fields";
import { qk, useInbounds, usePackages, usePaymentSettings, usePools, useTariffs } from "../../api/hooks";
import { Drawer, DrawerFooter, useConfirmAction } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { useToast } from "../../components/toast";
import { Field, Pill, Segmented, Skeleton } from "../../components/ui";
import { SwitchRow } from "../../components/switch";
import { t } from "../../i18n";
import { useFields, type FieldSetters } from "../../lib/draft";
import { days as daysText, rubles } from "../../lib/format";
import { useRecordDrawer } from "../../lib/opening";
import { LIFETIME_DAYS_PRESETS } from "../../lib/validate";
import { packageBody, packageFormOf, packageLine, type PackageForm } from "./packages-model";
import { canBuy, fitsTariff, quotasOf } from "./sale-rules";
import { CardHead } from "../../components/layout";
import { Select } from "../../components/select";

type Package = Schemas["PackageView"];
type Pool = Schemas["PoolView"];
type Tariff = Schemas["TariffView"];

/** The names of the tariffs that give the package as a gift with every payment. */
function giftIn(p: Package, tariffs: Tariff[] | undefined): string[] {
  return (tariffs ?? []).filter((tr) => tr.gifts.includes(p.id)).map((tr) => tr.name);
}

/** The tariffs that can buy the package now (canBuy). */
function buyersOf(p: Package, tariffs: Tariff[], inbounds: Inbound[] | undefined): Tariff[] {
  return tariffs.filter((tr) => canBuy(p, fitsTariff(p, quotasOf(tr, inbounds)), tr.id));
}

/** The packages; a new one is started from the page's header (`creating`) or the empty list. */
export function PackagesCard({ creating, onCreateClose }: { creating: boolean; onCreateClose: () => void }) {
  const packages = usePackages();
  const pools = usePools();
  const tariffs = useTariffs();
  const inbounds = useInbounds();
  const selling = usePaymentSettings().data?.enabled === true;
  const [edit, setEdit] = useState<Package | "new" | null>(null);
  const editor = useRecordDrawer(creating ? "new" : edit);
  const archive = useConfirmAction({
    mutationFn: (p: Package) => unwrap(api.DELETE("/api/v1/packages/{id}", { params: { path: { id: p.id } } })),
    invalidate: [qk.packages],
    okText: () => t("packages.archived"),
    title: (p) => t("packages.archiveTitle", { name: p.name }),
    // Archiving takes the package off the tariffs' gifts too (Packages.Archive): say whose.
    text: (p) => [t("packages.archiveText"), ...(giftIn(p, tariffs.data).length ? [t("packages.archiveGifts", { names: giftIn(p, tariffs.data).join(", ") })] : [])].join(" "),
    confirm: t("tariffs.archiveConfirm"),
  });

  return (
    <section className="card glass reveal">
      <CardHead title={t("packages.title")} sub={t("packages.sub")} />
      <QueryBoundary query={packages} pending={<Skeleton style={{ height: 64 }} />}>
        {(list) =>
          list.length === 0 ? (
            <p className="text-xs text-[var(--ink-500)]">{t("packages.none")}</p>
          ) : (
            <ul className="row-list">
              {list.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
                  <div className="min-w-0">
                    <div className="text-[13px] font-semibold">{p.name}</div>
                    <div className="text-xs text-[var(--ink-500)]">{packageLine(p, pools.data)}</div>
                    {/* Not before the tariffs load; a tariff gone since is its number. */}
                    {p.tariffs.length && tariffs.data ? (
                      <div className="text-xs text-[var(--ink-600)]">
                        {t("packages.forTariffs", { names: p.tariffs.map((id) => tariffs.data?.find((x) => x.id === id)?.name ?? `#${id}`).join(", ") })}
                      </div>
                    ) : null}
                    {giftIn(p, tariffs.data).length ? <div className="text-xs text-[var(--ink-600)]">{t("packages.giftIn", { names: giftIn(p, tariffs.data).join(", ") })}</div> : null}
                    {p.on_sale && tariffs.data && buyersOf(p, tariffs.data, inbounds.data).length === 0 ? (
                      <div className="text-xs text-[var(--honey-600)]">{t("packages.buyersNone")}</div>
                    ) : null}
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-[var(--ink-600)]">
                      {p.on_sale && selling ? <Pill tone="ok">{t("tariffs.onSale")}</Pill> : <Pill tone="off">{t("packages.notOnSale")}</Pill>}
                      {p.price_stars != null ? <span className="num">⭐ {p.price_stars}</span> : null}
                      {p.price_rub != null ? <span className="num">{rubles(p.price_rub)}</span> : null}
                    </div>
                  </div>
                  <div className="flex gap-1">
                    <button type="button" className="icon-btn" aria-label={t("packages.editLabel", { name: p.name })} onClick={() => setEdit(p)}>
                      <Pencil size={16} />
                    </button>
                    <button type="button" className="icon-btn" aria-label={t("packages.archiveLabel", { name: p.name })} onClick={() => archive.ask(p)}>
                      <Archive size={16} />
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      {editor.record ? (
        <PackageDrawer
          key={editor.key}
          pkg={editor.record}
          open={editor.open}
          onClosed={editor.onClosed}
          pools={pools.data ?? []}
          tariffs={tariffs.data ?? []}
          inbounds={inbounds.data}
          selling={selling}
          onClose={() => {
            setEdit(null);
            onCreateClose();
          }}
        />
      ) : null}
      {archive.dialog}
    </section>
  );
}

/** A new package, or one to change: mounted anew at each opening (useRecordDrawer), its form starts from pkg. */
function PackageDrawer({
  pkg,
  open,
  onClose,
  onClosed,
  pools,
  tariffs,
  inbounds,
  selling,
}: {
  pkg: Package | "new";
  open: boolean;
  onClose: () => void;
  onClosed: () => void;
  pools: Pool[];
  tariffs: Tariff[];
  inbounds: Inbound[] | undefined;
  selling: boolean;
}) {
  const p = pkg === "new" ? null : pkg;
  const { form, set, errors, save, submit } = usePackageForm(p, onClose);
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={p ? t("packages.edit") : t("packages.new")}
      meta={t("packages.drawerMeta")}
      footer={
        <DrawerFooter form="package-form" onCancel={onClose} loading={save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="package-form" onSubmit={submit} className="pt-5" noValidate>
        <PackageTrafficFields form={form} set={set} errors={errors} pools={pools} />
        {tariffs.length ? <PackageTariffsField form={form} set={set} tariffs={tariffs} inbounds={inbounds} error={errors.tariffs} /> : null}
        <PackageLifetimeField form={form} set={set} errors={errors} />
        <PackageSaleFields form={form} set={set} selling={selling} errors={errors} />
      </form>
    </Drawer>
  );
}

/** The package's form: its fields, from p or a new one's, the refusals under them, and the save, which shuts the drawer. */
function usePackageForm(p: Package | null, onClose: () => void) {
  const qc = useQueryClient();
  const toast = useToast();
  const [form, set] = useFields(() => packageFormOf(p));
  const [errors, setErrors] = useState<Record<string, string>>({});

  const save = useMutation({
    mutationFn: (body: Schemas["PackageBody"]) => (p ? unwrap(api.PUT("/api/v1/packages/{id}", { params: { path: { id: p.id } }, body })) : unwrap(api.POST("/api/v1/packages", { body }))),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.packages });
      toast.ok(p ? t("packages.saved") : t("packages.created"));
    },
    onError: (e) => {
      onFormError(e, toast, setErrors);
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const made = packageBody(form, p?.sort);
    if ("errors" in made) {
      setErrors(made.errors);
      return;
    }
    setErrors({});
    // The drawer shuts by the mutate's own callback: a late answer of an opening gone shuts nothing.
    save.mutate(made.body, { onSuccess: onClose });
  };
  return { form, set, errors, save, submit };
}

/** What the package is: its name, its size and where it adds traffic, the main quota or a group's. */
function PackageTrafficFields({ form, set, errors, pools }: { form: PackageForm; set: FieldSetters<PackageForm>; errors: Record<string, string>; pools: Pool[] }) {
  const { name, gb, pool } = form;
  return (
    <>
      <Field label={t("packages.name")} htmlFor="pk-name" error={errors.name}>
        <input id="pk-name" className="input" value={name} onChange={(e) => set.name(e.target.value)} maxLength={60} placeholder={t("packages.namePlaceholder")} aria-invalid={!!errors.name} autoFocus />
      </Field>
      <Field label={t("packages.size")} htmlFor="pk-gb" error={errors.bytes}>
        <div className="flex items-center gap-2">
          <input id="pk-gb" className="input max-w-[140px]" inputMode="decimal" value={gb} onChange={(e) => set.gb(e.target.value)} aria-invalid={!!errors.bytes} />
          <span className="text-[var(--ink-500)]">{t("units.gb")}</span>
        </div>
      </Field>
      <Field label={t("packages.target")} htmlFor="pk-pool" hint={t("packages.targetHint")} error={errors.pool_id}>
        <Select id="pk-pool" className="input max-w-[320px]" value={pool} onChange={(e) => set.pool(Number(e.target.value))}>
          <option value={0}>{t("pools.mainTraffic")}</option>
          {pools.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </Select>
      </Field>
    </>
  );
}

/** Whom the package is sold to: every tariff it fits, or the chosen ones; and the tariffs that would buy it as the form has it. */
function PackageTariffsField({ form, set, tariffs, inbounds, error }: { form: PackageForm; set: FieldSetters<PackageForm>; tariffs: Tariff[]; inbounds: Inbound[] | undefined; error?: string }) {
  const { pool, onSale, some, chosen } = form;
  // The tariffs the package as the form has it fits, and the ones that would buy it.
  const draftFits = (tr: Tariff) => fitsTariff({ pool_id: pool || null }, quotasOf(tr, inbounds));
  const draft = { on_sale: onSale, tariffs: some ? [...chosen] : [] };
  const buyers = tariffs.filter((tr) => canBuy(draft, draftFits(tr), tr.id));
  return (
    <Field label={t("packages.tariffs")} hint={some ? t("packages.tariffsHint") : undefined} error={error}>
      <Segmented
        label={t("packages.tariffs")}
        value={some ? "some" : "all"}
        onChange={(v) => set.some(v === "some")}
        options={[
          { value: "all", label: t("packages.tariffsAll") },
          { value: "some", label: t("packages.tariffsSome") },
        ]}
      />
      {some ? <ChosenTariffs tariffs={tariffs} chosen={chosen} set={set} draftFits={draftFits} /> : null}
      <BuyersNote buyers={buyers} onSale={onSale} />
    </Field>
  );
}

/** The tariffs to tick for a package sold to the chosen ones; one the package does not fit says so. */
function ChosenTariffs({ tariffs, chosen, set, draftFits }: { tariffs: Tariff[]; chosen: Set<number>; set: FieldSetters<PackageForm>; draftFits: (tr: Tariff) => boolean }) {
  return (
    <ul className="row-list mt-2 rounded-2xl border border-[var(--hairline)] px-3">
      {tariffs.map((tr) => {
        const fits = draftFits(tr);
        return (
          <li key={tr.id}>
            <label className={`flex items-center gap-2 py-2 text-[13px] ${fits ? "" : "text-[var(--ink-400)]"}`}>
              <input
                type="checkbox"
                className="check"
                checked={chosen.has(tr.id)}
                onChange={(e) => {
                  const next = new Set(chosen);
                  if (e.target.checked) next.add(tr.id);
                  else next.delete(tr.id);
                  set.chosen(next);
                }}
              />
              <span className="min-w-0 flex-1 truncate">{tr.name}</span>
              {fits ? null : <span className="text-xs">{t("packages.notFit")}</span>}
            </label>
          </li>
        );
      })}
    </ul>
  );
}

/** The tariffs that would buy the package; none on sale says why. */
function BuyersNote({ buyers, onSale }: { buyers: Tariff[]; onSale: boolean }) {
  if (buyers.length) {
    return (
      <p className="mt-2 text-xs">
        <span className="text-[var(--ink-500)]">{t("packages.buyers")}: </span>
        <span className="text-[var(--ink-700)]">{buyers.map((tr) => tr.name).join(", ")}</span>
      </p>
    );
  }
  if (onSale) {
    return (
      <p className="mt-2 text-xs text-[var(--honey-600)]" role="status">
        {t("packages.buyersNone")}
      </p>
    );
  }
  return <p className="mt-2 text-xs text-[var(--ink-500)]">{t("packages.buyersOff")}</p>;
}

/** How long the package lasts: until used up, until the period ends, or a number of days. */
function PackageLifetimeField({ form, set, errors }: { form: PackageForm; set: FieldSetters<PackageForm>; errors: Record<string, string> }) {
  const { lifetime, days } = form;
  return (
    <Field label={t("packages.lifetimeLabel")} htmlFor={lifetime === "days" ? "pk-days" : undefined} hint={t(`packages.lifetimeHint.${lifetime}`)} error={errors.days ?? errors.lifetime}>
      <Segmented
        label={t("packages.lifetimeLabel")}
        value={lifetime}
        onChange={set.lifetime}
        options={[
          { value: "used", label: t("packages.lifetime.used") },
          { value: "period", label: t("packages.lifetime.period") },
          { value: "days", label: t("packages.lifetimeDays") },
        ]}
      />
      {lifetime === "days" ? (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <input id="pk-days" className="input max-w-[100px]" inputMode="numeric" value={days} onChange={(e) => set.days(e.target.value)} aria-invalid={!!errors.days} />
          {LIFETIME_DAYS_PRESETS.map((n) => (
            <button key={n} type="button" className="chip-btn" onClick={() => set.days(String(n))}>
              {daysText(n)}
            </button>
          ))}
        </div>
      ) : null}
    </Field>
  );
}

/** The sale: whether the package is on sale, and its prices in Stars and in rubles. */
function PackageSaleFields({ form, set, selling, errors }: { form: PackageForm; set: FieldSetters<PackageForm>; selling: boolean; errors: Record<string, string> }) {
  const { onSale, stars, rub } = form;
  return (
    <div className="border-t border-[var(--hairline)] pt-4" role="group" aria-label={t("tariffs.sale")}>
      <SwitchRow className="mb-3 py-0" title={t("tariffs.sale")} label={t("tariffs.onSale")} sub={selling ? t("packages.saleSub") : t("packages.sellingOff")} checked={onSale} onChange={set.onSale} />
      {errors.on_sale ? (
        <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
          {errors.on_sale}
        </p>
      ) : null}
      <div className="grid gap-x-3 sm:grid-cols-2">
        <Field label={t("tariffs.priceStars")} htmlFor="pk-stars" error={errors.price_stars}>
          <div className="flex items-center gap-2">
            <input id="pk-stars" className="input max-w-[140px]" inputMode="numeric" value={stars} onChange={(e) => set.stars(e.target.value)} placeholder="75" aria-invalid={!!errors.price_stars} />
            <span className="text-[var(--ink-500)]">⭐</span>
          </div>
        </Field>
        <Field label={t("tariffs.priceRub")} htmlFor="pk-rub" hint={t("tariffs.priceRubHint")} error={errors.price_rub}>
          <div className="flex items-center gap-2">
            <input id="pk-rub" className="input max-w-[140px]" inputMode="decimal" value={rub} onChange={(e) => set.rub(e.target.value)} placeholder="79" aria-invalid={!!errors.price_rub} />
            <span className="text-[var(--ink-500)]">₽</span>
          </div>
        </Field>
      </div>
    </div>
  );
}
