// The versions of an installed addon of v3: the approved update that has not taken over yet, and what
// the catalog has to move to. Each move goes by the window of consent, the way a new addon does.
import { useState } from "react";
import { useAddonCatalog, type AddonInstall, type ConsentTarget } from "../../api/hooks";
import { Card } from "../../components/layout";
import { Button } from "../../components/ui";
import { t } from "../../i18n";
import { useRecordDrawer } from "../../lib/opening";
import { AddonConsentDrawer } from "./addon-consent";
import { changeText, isStanding, offeredFor, reasonText } from "./addon-install-model";
import { AddonLocalInstall } from "./addon-local-install";
import { VersionsDrawer } from "./addons-catalog-v3";
import type { CatalogV3Item } from "./addons-catalog-v3-model";

const CHANGES = ["added", "widened", "narrowed", "removed"] as const;

/** The approved update, until its first handshake, with what it changes. */
export function UpdateCard({ view }: { view: AddonInstall }) {
  const { update, diff, grant, next_grant: next } = view;
  if (!update) return null;
  const scopes = [...(next?.scopes ?? []), ...(grant?.scopes ?? [])];
  const groups = CHANGES.filter((kind) => diff?.[kind].length);
  const state = update.state === "suspended" ? "suspended" : isStanding(view) ? "stopped" : "waiting";
  return (
    <Card title={t("addonInstall.update.title", { version: update.version })}>
      <div className="flex flex-col gap-3 text-[13px]">
        <p>{t(`addonInstall.update.${state}`, { version: view.version })}</p>
        {state === "suspended" && update.reason ? <p>{reasonText(update.reason)}</p> : null}
        {groups.map((kind) => (
          <div key={kind}>
            <p className={kind === "added" || kind === "widened" ? "mb-1 font-medium text-[var(--honey-600)]" : "mb-1 font-medium"}>{t(`addonConsent.diff.${kind}`)}</p>
            <ul className="list-disc space-y-1 pl-4">
              {diff?.[kind].map((c, i) => (
                <li key={i} className="break-words">
                  <bdi>{changeText(c, scopes)}</bdi>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </Card>
  );
}

/** The ways to another version, or to the same one approved anew: from the place the addon came from, or by its files. */
export function VersionButtons({ view }: { view: AddonInstall }) {
  return view.source_kind === "local" ? <AddonLocalInstall /> : <FromCatalog view={view} />;
}

function FromCatalog({ view }: { view: AddonInstall }) {
  const offered = offeredFor(useAddonCatalog(view.ref).data, view);
  const [target, setTarget] = useState<ConsentTarget | null>(null);
  const [opened, setOpened] = useState<CatalogV3Item | null>(null);
  const versions = useRecordDrawer(opened);
  return (
    <>
      {offered?.again ? (
        <Button size="sm" variant="primary" onClick={() => setTarget(offered.again ?? null)}>
          {t("addonInstall.update.again")}
        </Button>
      ) : null}
      {offered?.update ? (
        <Button size="sm" variant={offered.again ? "glass" : "primary"} onClick={() => setTarget(offered.update ?? null)}>
          {t("addonInstall.update.do", { version: offered.item.version })}
        </Button>
      ) : null}
      {offered ? (
        <Button size="sm" onClick={() => setOpened(offered.item)}>
          {t("addonCatalog.versions")}
        </Button>
      ) : null}
      {versions.record ? (
        <VersionsDrawer
          key={versions.key}
          item={versions.record}
          open={versions.open}
          onClose={() => setOpened(null)}
          onClosed={versions.onClosed}
          onAsk={(next) => {
            setOpened(null);
            setTarget(next);
          }}
        />
      ) : null}
      <AddonConsentDrawer target={target} onClose={() => setTarget(null)} />
    </>
  );
}
