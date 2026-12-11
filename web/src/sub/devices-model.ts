// The admin's device rules as the subscriber's device list (devices.tsx) shows them: whether
// every place is taken, until when unbinding waits, when an unbound device may connect again,
// and the note under the list that sums them up.
import { t } from "../i18n";
import { dateShort, period, time } from "../lib/format";
import type { Info } from "./types";

/** What the device list shows of the admin's rules. */
export type DeviceRules = {
  online: boolean;
  full: boolean;
  /** The moment the next unbind is allowed while it is still ahead; "" when one is allowed now. */
  wait: string;
  /** The hours an unbound device stays away (Info.return_hours), 0 when the panel sent none. */
  returnHours: number;
  off: boolean;
};

/** A pause in hours, whole days as days. */
export function pause(hours: number): string {
  return hours % 24 === 0 ? t("sub.periodDays", { n: hours / 24 }) : t("sub.pauseHours", { n: hours });
}

/** When the next device may be unbound: the day and the time of `at`. */
export function unbindAfterText(at: string): string {
  return t("sub.unbindAfter", { date: dateShort(at), time: time(at) });
}

/** The admin's rules for the subscriber's devices; now is a time on the server's clock. */
export function deviceRules(info: Pick<Info, "device_mode" | "device_limit" | "devices" | "unbind_after" | "return_hours" | "unbind_off">, now: number): DeviceRules {
  // The online mode has no places to run out of: the limit is for devices connected at once.
  const online = info.device_mode === "online";
  return {
    online,
    full: !online && info.device_limit > 0 && (info.devices ?? []).length >= info.device_limit,
    wait: info.unbind_after && new Date(info.unbind_after).getTime() > now ? info.unbind_after : "",
    returnHours: info.return_hours ?? 0,
    // Only the admin unbinds: no buttons, and the note says whom to ask.
    off: !!info.unbind_off,
  };
}

/** The note under the list: what a device takes, then the unbind rules in force. */
export function devicesNote(info: Pick<Info, "unbinds_left" | "unbind_limit" | "unbind_days">, rules: DeviceRules): string {
  const { online, off, wait, returnHours } = rules;
  const left = info.unbinds_left ?? -1;
  return [
    t("sub.devicesNote"),
    online ? t("sub.devicesNoteOnline") : "",
    off ? t("sub.unbindOff") : "",
    !off && left >= 0 && !wait ? t("sub.unbindLeft", { left, limit: info.unbind_limit ?? 0, period: period(info.unbind_days ?? 1) }) : "",
    !off && returnHours > 0 ? t("sub.returnNote", { pause: pause(returnHours) }) : "",
    !off && returnHours < 0 ? t("sub.returnNever") : "",
  ]
    .filter(Boolean)
    .join(" ");
}
