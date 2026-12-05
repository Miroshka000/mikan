// Above the canvas: how to read and change it, the probes read anew, the layout reset. Under
// it: what the colours and the dashes of the links mean, in words.
import clsx from "clsx";
import { LayoutGrid, RefreshCw } from "lucide-react";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { TONE_COLOR } from "./view";

const LEGEND_LINE = 24;
/** The tones the legend explains; a refused draft link is a dashed red one, said where it is. */
const LEGEND = ["ok", "fail", "unknown", "warp", "draft"] as const;

export function Toolbar({ probing, onProbe, onReset }: { probing: boolean; onProbe: () => void; onReset: () => void }) {
  return (
    <div className="topo-toolbar">
      <p className="topo-hint">{t("topology.hint")}</p>
      <div className="topo-tools">
        <Button size="sm" loading={probing} onClick={onProbe}>
          {probing ? null : <RefreshCw size={16} aria-hidden />} {t("topology.refresh")}
        </Button>
        <Button size="sm" variant="ghost" onClick={onReset}>
          <LayoutGrid size={16} aria-hidden /> {t("topology.resetLayout")}
        </Button>
      </div>
    </div>
  );
}

export function Legend() {
  return (
    <ul className="topo-legend" aria-label={t("topology.legend.label")}>
      {LEGEND.map((tone) => (
        <li key={tone}>
          <svg width={LEGEND_LINE} height={8} aria-hidden>
            <line x1={0} y1={4} x2={LEGEND_LINE} y2={4} className={clsx("topo-legend-line", tone === "draft" && "is-draft")} style={{ stroke: TONE_COLOR[tone] }} />
          </svg>
          {t(`topology.legend.${tone}`)}
        </li>
      ))}
    </ul>
  );
}
