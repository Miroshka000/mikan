import { Link } from "@tanstack/react-router";
import { Blocks, Bot, Wallet } from "lucide-react";
import { codeText } from "../../api/client";
import type { AddonBrief, useAddonInstalls } from "../../api/hooks";
import { Button, Pill } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { useUnreadAlerts } from "../use-nav";
import { TierPill } from "./addon-consent-facts";
import { isFormer, reasonsOf, sourceOf, stateOf, updatesTo } from "./addon-install-model";
import { Group, Row } from "./addon-row";

/** The installed addons of protocol v3, with those of v1 and v2 that have no version of v3 yet, a row each that leads to its card. Nothing on a panel without any. */
export function InstalledV3({ installs }: { installs: ReturnType<typeof useAddonInstalls> }) {
  const unread = useUnreadAlerts()?.installs;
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
  const groups = [
    { title: t("addonInstall.group"), list: installs.data?.filter((i) => !isFormer(i)) },
    { title: t("addonInstall.formerGroup"), list: installs.data?.filter(isFormer) },
  ];
  return groups.map(({ title, list }) =>
    list?.length ? (
      <Group key={title} title={title} i={1}>
        {list.map((install) => (
          <InstallRow key={install.iid} install={install} alerts={unread?.find((u) => u.iid === install.iid)?.unread ?? 0} />
        ))}
      </Group>
    ) : null,
  );
}

function InstallRow({ install, alerts }: { install: AddonBrief; alerts: number }) {
  const name = localized(install.name, install.ref);
  const updating = updatesTo(install);
  const works = install.state === "running" || install.state === "installing";
  return (
    <Row
      icon={install.holder ? Bot : install.payment ? Wallet : Blocks}
      name={name}
      marks={
        <>
          <TierPill tier={install.tier} />
          {updating ? <Pill tone="off">{t("addonInstall.updateTo", { version: updating })}</Pill> : null}
          {alerts > 0 ? (
            <Link to="/addons/installed/$iid" params={{ iid: install.iid }} search={{ tab: "alerts" }}>
              <Pill tone="warn">{t("addonAlerts.unread", { n: alerts })}</Pill>
            </Link>
          ) : null}
        </>
      }
      sub={[install.ref, install.version && `v${install.version}`, sourceOf(install)].filter(Boolean).join(" · ")}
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
