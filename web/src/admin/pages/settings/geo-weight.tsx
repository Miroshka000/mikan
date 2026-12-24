import clsx from "clsx";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { bytes } from "../../../lib/format";

/** Warns when a profile's geoip and geosite files exceed the iOS NetworkExtension memory limit (50 MiB). */
export function GeoWeightWarning({ geo, className }: { geo?: Schemas["GeoWeight"] | null; className?: string }) {
  if (!geo || !geo.exceeds) return null;
  const list = geo.files
    .filter((f) => f.size > 0)
    .map((f) => `${f.kind}: ${bytes(f.size)}`)
    .join(" · ");
  return (
    <div className={clsx("banner warn flex flex-col gap-1", className)} role="alert">
      <strong className="text-[13px] font-semibold">
        {t("settings.geoWeight.title", { total: bytes(geo.total), limit: bytes(geo.limit) })}
      </strong>
      <p className="text-xs leading-relaxed">{t("settings.geoWeight.body")}</p>
      {list ? <p className="mono text-[11px] opacity-80">{t("settings.geoWeight.files", { list })}</p> : null}
    </div>
  );
}
