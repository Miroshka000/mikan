// The red strip across every page while the admin's developer mode of addons is on: until when,
// and the way to end it, so the mode is never forgotten.
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import { errorText } from "../api/client";
import { addonNames, useAddonsV3, useDevMode, useTurnOffDevMode } from "../api/hooks";
import { Confirm } from "../components/overlay";
import { useToast } from "../components/toast";
import { Button } from "../components/ui";
import { t, useLocale } from "../i18n";
import { dateTime, timeLeft } from "../lib/format";
import { useBarHeight } from "./bar-height";

export function DevModeBar() {
  // Nothing of the addons v3 is shown, or asked for, on a panel that does not run them.
  return useAddonsV3() ? <WatchedMode /> : null;
}

function WatchedMode() {
  const { until, now } = useDevMode(true);
  return until ? <LiveMode until={until} now={now} /> : null;
}

function LiveMode({ until, now }: { until: string; now: number }) {
  useBarHeight("devMode");
  useLocale();
  return (
    <div className="support-bar dev-mode-bar" role="region" aria-label={t("settings.devMode.barLabel")}>
      <TriangleAlert size={16} className="shrink-0" aria-hidden />
      <p className="min-w-0 flex-1 truncate">
        <b>{t("settings.devMode.barTitle", { until: dateTime(until) })}</b>
        <span className="support-bar-more"> · {t("settings.devMode.left", { left: timeLeft(until, now) })}</span>
      </p>
      <Link to="/settings" search={{ tab: "security" }} hash="addon-dev-mode" className="support-bar-link">
        {t("settings.devMode.details")}
      </Link>
      <TurnOffDevMode size="sm" />
    </div>
  );
}

/** Ends the mode, once the admin has read what it takes from their addons. */
export function TurnOffDevMode({ size }: { size?: "sm" }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const off = useTurnOffDevMode();
  const turnOff = async () => {
    try {
      const { suspended, not_stopped } = await off.mutateAsync();
      toast.ok(suspended.length > 0 ? t("settings.devMode.offSuspended", { n: suspended.length }) : t("settings.devMode.offDone"));
      if (not_stopped.length > 0) toast.error(t("settings.devMode.notStopped", { addons: (await addonNames(qc, not_stopped)).join(", ") }));
    } catch (e) {
      toast.error(errorText(e));
    }
    setConfirm(false);
  };
  return (
    <>
      <Button size={size} onClick={() => setConfirm(true)}>
        {t("common.disable")}
      </Button>
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={t("settings.devMode.offTitle")}
        text={t("settings.devMode.offText")}
        confirm={t("common.disable")}
        danger
        loading={off.isPending}
        onConfirm={() => void turnOff()}
      />
    </>
  );
}
