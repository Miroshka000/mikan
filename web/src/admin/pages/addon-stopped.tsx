// The card of an addon of v1 or v2 after the update to v3 (spec §16.8): why it does not run, what is kept
// of it, its version of v3 if there is one, and its removal.
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { codeText } from "../../api/client";
import { useAddonSuccessor, useRetryAddonMove, type AddonInstall, type ConsentTarget } from "../../api/hooks";
import { Card } from "../../components/layout";
import { useToast } from "../../components/toast";
import { Button, Pill } from "../../components/ui";
import { t } from "../../i18n";
import { bytes, dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { AddonConsentDrawer } from "./addon-consent";
import { InstallActions } from "./addon-install-actions";
import { FactList, type Fact } from "./addon-install-facts";
import { reasonsOf, sourceOf, stateOf } from "./addon-install-model";
import { AddonLocalInstall } from "./addon-local-install";
import { ShieldBanner } from "./market-parts";

export function FormerAddon({ view, name, readOnly }: { view: AddonInstall; name: string; readOnly: boolean }) {
  const state = stateOf(view);
  const failure = view.move_failure;
  const facts: Fact[] = [
    [t("addonInstall.source"), <bdi>{sourceOf(view)}</bdi>],
    [t("addonStopped.kept"), bytes(view.kept_bytes ?? 0)],
    [t("addonInstall.changedAt"), dateTime(view.updated_at)],
  ];
  if (view.version) facts.unshift([t("addons.version"), <span className="num">{view.version}</span>]);
  return (
    <Card title={t("addonInstall.tabs.overview")} aside={<Pill tone={state.tone}>{state.text}</Pill>}>
      <div className="flex flex-col gap-4 text-[13px]">
        {reasonsOf(view).map((why) => (
          <p key={why}>{why}</p>
        ))}
        {failure ? <p className="banner err">{localized(failure.text, failure.code)}</p> : null}
        <FactList facts={facts} />
        {failure ? readOnly ? null : <RetryMove iid={view.iid} name={name} /> : <SuccessorPart iid={view.iid} readOnly={readOnly} />}
        {readOnly ? <p className="muted">{t("addonInstall.readOnly")}</p> : <InstallActions view={view} name={name} />}
      </div>
    </Card>
  );
}

export function RetryMove({ iid, name }: { iid: string; name: string }) {
  const toast = useToast();
  const retry = useRetryAddonMove(iid);
  return (
    <div>
      <Button
        size="sm"
        loading={retry.isPending}
        aria-label={`${t("common.retry")}: ${name}`}
        onClick={() => retry.mutate(undefined, { onSuccess: () => toast.ok(t("addonStopped.retrying", { name })), onError: (e) => toast.error(codeText(e)) })}
      >
        {t("common.retry")}
      </Button>
    </div>
  );
}

/** The version of v3 that may take the place of the addon, or why there is none to offer. */
function SuccessorPart({ iid, readOnly }: { iid: string; readOnly: boolean }) {
  const successor = useAddonSuccessor(iid);
  const [target, setTarget] = useState<ConsentTarget | null>(null);
  const s = successor.data;
  const again = (
    <Button size="sm" loading={successor.isFetching} onClick={() => void successor.refetch()}>
      {t("common.retry")}
    </Button>
  );
  if (!s) {
    return successor.isError ? (
      <div className="flex flex-wrap items-center gap-3" role="alert">
        <span className="text-[var(--berry-600)]">{codeText(successor.error)}</span>
        {again}
      </div>
    ) : (
      <p className="text-[var(--ink-500)]" role="status">
        {t("addonStopped.looking")}
      </p>
    );
  }
  if (s.state === "own") return <OwnVersion readOnly={readOnly} />;
  const { ref, version, kind, source_id } = s;
  if (s.state !== "available" || !ref) {
    return (
      <div className="flex flex-wrap items-center gap-3">
        <span>{t(`addonStopped.${s.state === "unknown" ? "unknown" : "none"}`)}</span>
        {again}
      </div>
    );
  }
  return (
    <>
      {s.proof === "none" ? (
        <ShieldBanner>
          {t("addonStopped.dataStay")}
          {s.reason ? ` ${t(`addonConsent.previous.reason.${s.reason}`)}` : null}
        </ShieldBanner>
      ) : (
        <p>{t("addonStopped.dataMayGo")}</p>
      )}
      {readOnly ? null : (
        <div>
          <Button size="sm" variant="primary" onClick={() => setTarget({ kind: "listed", ref, version, from: kind, source_id })}>
            {t("addonStopped.install", { version: version ?? "" })}
          </Button>
        </div>
      )}
      <AddonConsentDrawer target={target} onClose={() => setTarget(null)} />
    </>
  );
}

/** An addon of the admin's own: nobody lists its version of v3, he builds it himself. */
function OwnVersion({ readOnly }: { readOnly: boolean }) {
  return (
    <div className="flex flex-col gap-3">
      <p>{t("addonStopped.own")}</p>
      {readOnly ? null : (
        <div className="flex flex-wrap items-center gap-3">
          <AddonLocalInstall />
          <Link to="/addons/own-bot" className="link-btn">
            {t("ownBot.open")}
          </Link>
        </div>
      )}
    </div>
  );
}
