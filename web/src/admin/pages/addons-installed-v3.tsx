import { Link } from "@tanstack/react-router";
import { Blocks, Bot, Wallet } from "lucide-react";
import { codeText } from "../../api/client";
import type { AddonBrief, useAddonInstalls } from "../../api/hooks";
import { Button, Pill } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { TierPill } from "./addon-consent-facts";
import { reasonsOf, sourceOf, stateOf } from "./addon-install-model";
import { Group, Row } from "./addon-row";

/** The installed addons of protocol v3, a row each that leads to its card. Nothing on a panel without any. */
export function InstalledV3({ installs }: { installs: ReturnType<typeof useAddonInstalls> }) {
  if (installs.isError && !installs.data) {
    return (
      <div className="banner err flex-wrap" role="alert">
        <span className="min-w-[min(100%,240px)] flex-1 break-words">
          {t("addonInstall.loadFailed")}: {codeText(installs.error)}
        </span>
        <Button size="sm" loading={installs.isFetching} onClick={() => void installs.refetch()}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }
  if (!installs.data?.length) return null;
  return (
    <Group title={t("addonInstall.group")} i={1}>
      {installs.data.map((install) => (
        <InstallRow key={install.iid} install={install} />
      ))}
    </Group>
  );
}

function InstallRow({ install }: { install: AddonBrief }) {
  const name = localized(install.name, install.ref);
  const works = install.state === "running" || install.state === "installing";
  return (
    <Row
      icon={install.holder ? Bot : install.payment ? Wallet : Blocks}
      name={name}
      marks={
        <>
          <TierPill tier={install.tier} />
          {install.update ? <Pill tone="off">{t("addonInstall.updateTo", { version: install.update.version })}</Pill> : null}
        </>
      }
      sub={`${install.ref} · v${install.version} · ${sourceOf(install)}`}
      error={works ? null : reasonsOf(install).join(" ")}
      state={stateOf(install)}
      actions={
        <Link to="/addons/installed/$iid" params={{ iid: install.iid }} className="btn btn-glass btn-sm" aria-label={t("addonInstall.openLabel", { name })}>
          {t("addonInstall.open")}
        </Link>
      }
    />
  );
}
