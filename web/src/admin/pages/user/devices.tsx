import { Ban, Hourglass, Laptop, Layers, Pencil, RotateCw, Server, Smartphone, Unlink } from "lucide-react";
import { useState } from "react";
import { ApiError, errorText, type Schemas, type User } from "../../../api/client";
import { useBoundDevices, useDeviceBans, useDevices, userActions, useSettings, useUserMutation, useUserOnline } from "../../../api/hooks";
import { Confirm, NameDialog } from "../../../components/overlay";
import { QueryBoundary } from "../../../components/query";
import { useToast } from "../../../components/toast";
import { Button, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { DEVICE_NAME_MAX, desktopOS, deviceDetails, deviceLabel, reportedName } from "../../../lib/devices";
import { ago, bytes, dateShort, maskIP, time } from "../../../lib/format";
import { DeviceModePicker, modeOf } from "./device-mode";
import { LimitPicker } from "./limit-picker";
import { Section } from "./section";

export function DevicesSection({ u }: { u: User }) {
  const devices = useDevices(u.id);
  // With binding a place is a bound device; addresses are only where they connect from.
  const binding = !!useSettings().data?.device_binding;
  const toast = useToast();
  const update = useUserMutation(userActions.update);
  return (
    <Section title={t("userDrawer.devices")} aside={
        binding && modeOf(u) === "bound"
          ? t("userDrawer.devicesAsideBound", { used: u.bound_devices, limit: u.device_limit ?? "∞", online: u.online_ips.length })
          : t("userDrawer.devicesAside", { online: u.online_ips.length, limit: u.device_limit ?? "∞" })
      }>
      <div className="mb-4 flex flex-col gap-3">
        <LimitPicker
          label={t("userDrawer.deviceLimit")}
          value={u.device_limit}
          presets={[1, 2, 3, 5, 10]}
          min={1}
          max={100}
          busy={update.isPending}
          onChange={(n, done) =>
            update.mutate({ id: u.id, body: n === null ? { devices_unlimited: true } : { device_limit: n } }, { onSuccess: done, onError: (e) => toast.error(errorText(e)) })
          }
        />
        {u.device_limit != null ? (
          <DeviceModePicker
            label={t("deviceMode.label")}
            value={modeOf(u)}
            busy={update.isPending}
            onChange={(m) => update.mutate({ id: u.id, body: { device_mode: m } }, { onError: (e) => toast.error(errorText(e)) })}
          />
        ) : null}
        {modeOf(u) === "bound" ? (
          <div>
            <LimitPicker
              label={t("userDrawer.ipLimit")}
              value={u.ip_limit}
              presets={[1, 2, 3, 5, 10]}
              min={1}
              max={1000}
              busy={update.isPending}
              onChange={(n, done) =>
                update.mutate({ id: u.id, body: n === null ? { ip_unlimited: true } : { ip_limit: n } }, { onSuccess: done, onError: (e) => toast.error(errorText(e)) })
              }
            />
            <p className="mt-1.5 text-xs text-[var(--ink-500)]">{t("userDrawer.ipLimitHint")}</p>
          </div>
        ) : null}
      </div>
      <BoundDevices u={u} />
      <OnlineNow u={u} />
      <h4 className="mt-5 mb-2 text-xs font-medium text-[var(--ink-500)]">{t("userDrawer.addresses")}</h4>
      <QueryBoundary query={devices} pending={<Skeleton style={{ height: 52, borderRadius: 16 }} />}>
        {(list) =>
          list.length === 0 ? (
            <p className="text-[13px] text-[var(--ink-500)]">{t("userDrawer.noDevices")}</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {list.slice(0, 8).map((d) => (
                <li key={d.ip} className="panel-soft grid grid-cols-[36px_minmax(0,1fr)] items-center gap-3 p-2">
                  <span className="grid h-9 w-9 place-items-center rounded-[10px] bg-[var(--hover)] text-[var(--ink-600)]"><Smartphone size={18} /></span>
                  <div className="min-w-0">
                    <div className="text-[13px] font-medium">{binding ? t("userDrawer.address") : t("userDrawer.device")}</div>
                    <div className="text-xs text-[var(--ink-500)]">
                      <span className="mono">{maskIP(d.ip)}</span> · {d.online ? <span className="text-[var(--leaf-700)]">{t("users.onlineNow")}</span> : ago(d.last_seen)}
                    </div>
                  </div>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <p className="mt-2 text-xs text-[var(--ink-500)]">{binding ? t("userDrawer.devicesNoteBound") : t("userDrawer.devicesNote")}</p>
    </Section>
  );
}

type BoundDevice = Schemas["BoundDeviceView"];
type DeviceBan = Schemas["DeviceBanView"];

/** What to call a bound device: its own name, else what its app reported. */
function deviceName(d: BoundDevice): string {
  return d.hwid || d.name ? deviceLabel(d, t("userDrawer.device")) : t("userDrawer.sharedPlace");
}

/** What the device's own name falls back to: the placeholder of the rename field. */
function reported(d: BoundDevice): string {
  return d.hwid ? reportedName(d) || t("userDrawer.device") : t("userDrawer.sharedPlace");
}

/** A bound device and what the admin picked to do with it. */
type DevicePick = { d: BoundDevice; act: "unbind" | "ban" | "rename" };

function BoundDevices({ u }: { u: User }) {
  const settings = useSettings();
  const bound = useBoundDevices(u.id);
  const actions = useDeviceActions(u);
  const list = bound.data ?? [];
  if (!settings.data?.device_binding && list.length === 0) return <DeviceBans u={u} />;
  return (
    <>
      <h4 className="mb-2 flex justify-between gap-2 text-xs font-medium text-[var(--ink-500)]">
        {t("userDrawer.boundTitle")}
        {bound.data ? <span className="num">{u.device_limit != null && modeOf(u) === "bound" ? t("userDrawer.boundCount", { n: list.length, limit: u.device_limit }) : list.length}</span> : null}
      </h4>
      <QueryBoundary query={bound} pending={<Skeleton style={{ height: 52, borderRadius: 16 }} />}>
        {(devs) =>
          devs.length === 0 ? (
            <p className="text-[13px] text-[var(--ink-500)]">{t("userDrawer.boundEmpty")}</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {devs.map((d) => (
                <BoundDeviceRow key={d.id} d={d} onPick={actions.setPick} />
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <p className="mt-2 text-xs text-[var(--ink-500)]">{settings.data?.device_require_hwid ? t("userDrawer.boundNoteStrict") : t("userDrawer.boundNote")}</p>
      <DeviceBans u={u} />
      <DeviceDialogs actions={actions} />
    </>
  );
}

/** A bound device: what it is, where and when it was seen, its traffic, and the buttons to rename, ban or unbind it. */
function BoundDeviceRow({ d, onPick }: { d: BoundDevice; onPick: (pick: DevicePick) => void }) {
  const name = deviceName(d);
  const meta = deviceDetails(d, !!d.hwid);
  return (
    <li className="panel-soft grid grid-cols-[36px_minmax(0,1fr)_auto] items-center gap-3 p-2">
      <span className="grid h-9 w-9 place-items-center rounded-[10px] bg-[var(--hover)] text-[var(--ink-600)]" aria-hidden>
        {!d.hwid ? <Layers size={18} /> : desktopOS.test(d.os) ? <Laptop size={18} /> : <Smartphone size={18} />}
      </span>
      <div className="min-w-0">
        <div className="truncate text-[13px] font-medium" title={name}>
          {name}
        </div>
        {/* The model and the app give way, whether it is online now stays whole. */}
        <div className="flex min-w-0 text-xs text-[var(--ink-500)]">
          {meta ? (
            <span className="min-w-0 truncate" title={meta}>
              {meta}
            </span>
          ) : null}
          <span className="shrink-0 whitespace-nowrap">
            {meta ? "\u00a0· " : ""}
            {d.online ? <span className="text-[var(--leaf-700)]">{t("users.onlineNow")}</span> : ago(d.last_seen)}
          </span>
        </div>
        <div className="truncate text-xs text-[var(--ink-500)]">
          {d.last_ip
            ? t("userDrawer.deviceSeen", { ip: maskIP(d.last_ip), when: dateShort(d.created_at) })
            : t("userDrawer.deviceBoundAt", { when: dateShort(d.created_at) })}
        </div>
        {d.traffic_up + d.traffic_down > 0 ? (
          <div className="num text-xs text-[var(--ink-500)]" title={t("userDrawer.deviceTrafficHint")}>
            {t("userDrawer.deviceTraffic", { down: bytes(d.traffic_down), up: bytes(d.traffic_up) })}
          </div>
        ) : null}
      </div>
      <div className="flex items-center gap-1">
        <button type="button" className="icon-btn" aria-label={t("userDrawer.renameDeviceLabel", { name })} title={t("userDrawer.renameDevice")} onClick={() => onPick({ d, act: "rename" })}>
          <Pencil size={16} aria-hidden />
        </button>
        {/* Only a device with its own id: the shared place is anyone's app without one. */}
        {d.hwid ? (
          <button type="button" className="icon-btn" aria-label={t("userDrawer.banLabel", { name })} title={t("userDrawer.ban")} onClick={() => onPick({ d, act: "ban" })}>
            <Ban size={16} aria-hidden />
          </button>
        ) : null}
        <button type="button" className="icon-btn" aria-label={t("userDrawer.unbindLabel", { name })} title={t("userDrawer.unbind")} onClick={() => onPick({ d, act: "unbind" })}>
          <Unlink size={16} aria-hidden />
        </button>
      </div>
    </li>
  );
}

type DeviceActions = ReturnType<typeof useDeviceActions>;

/**
 * The bound device picked for an action, and the actions its dialogs confirm: the unbind, the
 * ban and the new name, each closing the dialog once it is done. They belong to the list, not
 * to its dialogs: the answer to a mutation reaches its callbacks only while the component that
 * asked is mounted, and the dialogs go once the list has nothing but bans to show.
 */
function useDeviceActions(u: User) {
  const unbind = useUserMutation(userActions.unbindDevice, "devices");
  const ban = useUserMutation(userActions.banDevice, "devices");
  const rename = useUserMutation(userActions.renameDevice, "devices");
  const toast = useToast();
  const [pick, setPick] = useState<DevicePick | null>(null);
  const close = () => {
    rename.reset();
    setPick(null);
  };
  const fail = (e: unknown) => toast.error(errorText(e));
  // A refused name stands under the field; anything else is a toast.
  const renameError = rename.error instanceof ApiError ? rename.error.fields.name : undefined;
  // What the unbind and the ban of device d do once done: say so, and close the dialog.
  const doneWith = (d: BoundDevice, word: "userDrawer.unbound" | "userDrawer.banned") => ({
    onSuccess: () => {
      toast.ok(t(word, { name: deviceName(d) }));
      close();
    },
    onError: fail,
  });
  const confirmUnbind = () => pick && unbind.mutate({ id: u.id, device: pick.d.id }, doneWith(pick.d, "userDrawer.unbound"));
  const confirmBan = () => pick && ban.mutate({ id: u.id, device: pick.d.id }, doneWith(pick.d, "userDrawer.banned"));
  const submitName = (name: string) =>
    pick &&
    rename.mutate(
      { id: u.id, device: pick.d.id, name },
      {
        onSuccess: (r) => {
          toast.ok(r.name ? t("userDrawer.deviceRenamed", { name: r.name }) : t("userDrawer.deviceNameCleared"));
          close();
        },
        onError: (e) => {
          if (!(e instanceof ApiError && e.fields.name)) fail(e);
        },
      },
    );
  return { pick, setPick, close, unbind, ban, rename, renameError, confirmUnbind, confirmBan, submitName };
}

/** The dialogs of the picked bound device: to unbind it, to ban it and to rename it. */
function DeviceDialogs({ actions }: { actions: DeviceActions }) {
  const { pick, close, unbind, ban, rename, renameError, confirmUnbind, confirmBan, submitName } = actions;
  return (
    <>
      <Confirm
        open={pick?.act === "unbind"}
        onOpenChange={(v) => !v && close()}
        title={t("userDrawer.unbindTitle", { name: pick ? deviceName(pick.d) : "" })}
        text={pick && !pick.d.hwid ? t("userDrawer.unbindSharedText") : t("userDrawer.unbindText")}
        confirm={t("userDrawer.unbind")}
        danger
        loading={unbind.isPending}
        onConfirm={confirmUnbind}
      />
      <Confirm
        open={pick?.act === "ban"}
        onOpenChange={(v) => !v && close()}
        title={t("userDrawer.banTitle", { name: pick ? deviceName(pick.d) : "" })}
        text={t("userDrawer.banText")}
        confirm={t("userDrawer.ban")}
        danger
        loading={ban.isPending}
        onConfirm={confirmBan}
      />
      <NameDialog
        open={pick?.act === "rename"}
        onOpenChange={(v) => !v && close()}
        title={t("userDrawer.renameDeviceTitle")}
        label={t("userDrawer.renameDeviceField")}
        hint={t("userDrawer.renameDeviceHint")}
        initial={pick?.d.name ?? ""}
        placeholder={pick ? reported(pick.d) : undefined}
        maxLength={DEVICE_NAME_MAX}
        optional
        error={renameError}
        loading={rename.isPending}
        onSubmit={submitName}
      />
    </>
  );
}

type OnlineRow = Schemas["UserOnlineView"];

/**
 * Where the user is online now, by node and by keys (a bound device's or the user's own),
 * as the nodes last reported. Nothing shows while nobody is online. A row's button, or the
 * one for all of them, has the nodes close those connections and keep the access: the apps
 * connect again at once. A node too old for it is skipped and named.
 */
function OnlineNow({ u }: { u: User }) {
  const online = useUserOnline(u.id);
  const bound = useBoundDevices(u.id);
  const reset = useUserMutation(userActions.resetConnections, "devices");
  const toast = useToast();
  // null: nothing picked; "all": every node and key; else one row.
  const [pick, setPick] = useState<OnlineRow | "all" | null>(null);
  const list = online.data ?? [];
  if (list.length === 0) return null;
  const device = (id: number | null) => {
    const d = id == null ? undefined : bound.data?.find((b) => b.id === id);
    return d ? deviceName(d) : t("userDrawer.liveOwnKeys");
  };
  const where = (s: OnlineRow) => `${s.node_name || `#${s.node_id}`} · ${device(s.device_id)}`;
  const run = () => {
    if (!pick) return;
    // The user's own keys are device 0: null in the list means them, not "all keys".
    const body = pick === "all" ? {} : { node_id: pick.node_id, device_id: pick.device_id ?? 0 };
    reset.mutate(
      { id: u.id, ...body },
      {
        onSuccess: (r) => {
          const skipped = r.nodes.filter((n) => n.status !== "ok").map((n) => n.node_name || `#${n.node_id}`);
          if (skipped.length > 0) toast.error(t("userDrawer.liveResetSkipped", { n: r.closed, nodes: skipped.join(", ") }));
          else toast.ok(t("userDrawer.liveResetDone", { n: r.closed }));
          setPick(null);
        },
        onError: (e) => toast.error(errorText(e)),
      },
    );
  };
  return (
    <>
      <h4 className="mt-5 mb-2 flex items-center justify-between gap-2 text-xs font-medium text-[var(--ink-500)]">
        {t("userDrawer.liveTitle")}
        <span className="flex items-center gap-2">
          <span className="num">{list.length}</span>
          {list.length > 1 ? (
            <Button size="sm" variant="ghost" onClick={() => setPick("all")}>
              {t("userDrawer.liveResetAll")}
            </Button>
          ) : null}
        </span>
      </h4>
      <ul className="flex flex-col gap-2" aria-label={t("userDrawer.liveTitle")}>
        {list.map((s) => (
          <li key={`${s.node_id}-${s.device_id ?? 0}`} className="panel-soft grid grid-cols-[36px_minmax(0,1fr)_auto] items-center gap-3 p-2">
            <span className="grid h-9 w-9 place-items-center rounded-[10px] bg-[var(--hover)] text-[var(--leaf-700)]" aria-hidden>
              <Server size={18} />
            </span>
            <div className="min-w-0">
              <div className="truncate text-[13px] font-medium">{where(s)}</div>
              <div className="truncate text-xs text-[var(--ink-500)]">
                {s.online_ips.length > 0 ? <span className="mono">{s.online_ips.map(maskIP).join(", ")}</span> : null}
                {s.online_ips.length > 0 ? " · " : ""}
                <span className="num">{t("userDrawer.liveConns", { n: s.conns })}</span>
              </div>
            </div>
            <button type="button" className="icon-btn" aria-label={t("userDrawer.liveResetLabel", { name: where(s) })} title={t("userDrawer.liveReset")} onClick={() => setPick(s)}>
              <RotateCw size={16} aria-hidden />
            </button>
          </li>
        ))}
      </ul>
      <p className="mt-2 text-xs text-[var(--ink-500)]">{t("userDrawer.liveNote")}</p>
      <Confirm
        open={pick != null}
        onOpenChange={(v) => !v && setPick(null)}
        title={pick === "all" ? t("userDrawer.liveResetAllTitle") : t("userDrawer.liveResetTitle", { name: pick ? where(pick) : "" })}
        text={t("userDrawer.liveResetText")}
        confirm={t("userDrawer.liveReset")}
        loading={reset.isPending}
        onConfirm={run}
      />
    </>
  );
}

/**
 * Devices banned from the subscription: they get no keys until the admin lets them back.
 * A device the subscriber unbound is here too while it may not come back (until): the
 * admin may let it in earlier.
 */
function DeviceBans({ u }: { u: User }) {
  const bans = useDeviceBans(u.id);
  const unban = useUserMutation(userActions.unbanDevice, "devices");
  const toast = useToast();
  const [pick, setPick] = useState<DeviceBan | null>(null);
  const label = (b: DeviceBan) => b.label || t("userDrawer.device");
  const list = bans.data ?? [];
  // Nothing to show when nothing is banned: most clients never have a ban.
  if (bans.isSuccess && list.length === 0) return null;
  return (
    <>
      <h4 className="mt-5 mb-2 flex justify-between gap-2 text-xs font-medium text-[var(--ink-500)]">
        {t("userDrawer.bansTitle")}
        {bans.data ? <span className="num">{list.length}</span> : null}
      </h4>
      <QueryBoundary query={bans} pending={<Skeleton style={{ height: 52, borderRadius: 16 }} />}>
        {(rows) => (
          <ul className="flex flex-col gap-2" aria-label={t("userDrawer.bansTitle")}>
            {rows.map((b) => (
              <li key={b.id} className="panel-soft grid grid-cols-[36px_minmax(0,1fr)_auto] items-center gap-3 p-2">
                <span className={`grid h-9 w-9 place-items-center rounded-[10px] bg-[var(--hover)] ${b.until || b.forever ? "text-[var(--mikan-600)]" : "text-[var(--berry-600)]"}`} aria-hidden>
                  {b.until || b.forever ? <Hourglass size={18} /> : <Ban size={18} />}
                </span>
                <div className="min-w-0">
                  <div className="truncate text-[13px] font-medium" title={label(b)}>
                    {label(b)}
                  </div>
                  <div className="truncate text-xs text-[var(--ink-500)]">
                    {b.forever
                      ? t("userDrawer.pausedForever")
                      : b.until
                      ? t("userDrawer.pausedUntil", { when: dateShort(b.until), time: time(b.until) })
                      : b.admin
                        ? t("userDrawer.bannedBy", { when: dateShort(b.banned_at), admin: b.admin })
                        : t("userDrawer.bannedAt", { when: dateShort(b.banned_at) })}
                  </div>
                </div>
                <Button size="sm" variant="ghost" onClick={() => setPick(b)} aria-label={t("userDrawer.unbanLabel", { name: label(b) })}>
                  {t("userDrawer.unban")}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </QueryBoundary>
      <Confirm
        open={pick !== null}
        onOpenChange={(v) => !v && setPick(null)}
        title={t(pick?.until || pick?.forever ? "userDrawer.unpauseTitle" : "userDrawer.unbanTitle", { name: pick ? label(pick) : "" })}
        text={t("userDrawer.unbanText")}
        confirm={t("userDrawer.unban")}
        loading={unban.isPending}
        onConfirm={() =>
          pick &&
          unban.mutate(
            { id: u.id, ban: pick.id },
            {
              onSuccess: () => {
                toast.ok(t("userDrawer.unbanned", { name: label(pick) }));
                setPick(null);
              },
              onError: (e) => toast.error(errorText(e)),
            },
          )
        }
      />
    </>
  );
}
