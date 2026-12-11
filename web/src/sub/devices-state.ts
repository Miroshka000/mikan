// What the subscriber does with their devices (devices.tsx): renames one, or is asked before one
// is unbound, and where the focus goes after each.
import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { unbindAfterText } from "./devices-model";
import { postJSON } from "./net";

/** The device list's state: the device being renamed, the one asked about, and the unbind under way with its refusal. */
export function useDeviceActions(subURL: string, reload: () => Promise<void>) {
  const [confirm, setConfirm] = useState<number | null>(null);
  const [renaming, setRenaming] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // The button that opened the confirmation: focus goes back to it, not to the page's top.
  const opener = useRef<number | null>(null);

  useEffect(() => {
    if (confirm !== null || opener.current === null) return;
    // Cancelled: the button is back, give it the focus again.
    document.getElementById(`unbind-${opener.current}`)?.focus();
    opener.current = null;
  }, [confirm]);

  const ask = (id: number) => {
    opener.current = id;
    setRenaming(null);
    setConfirm(id);
  };

  const toggleRename = (id: number) => {
    // Not a cancel: the rename field keeps the focus, the unbind button asked about does not take it back.
    opener.current = null;
    setConfirm(null);
    setRenaming(renaming === id ? null : id);
  };

  const doneRenaming = async (id: number, saved: boolean) => {
    if (saved) await reload();
    setRenaming(null);
    document.getElementById(`rename-${id}`)?.focus();
  };

  const unbind = async (id: number) => {
    setBusy(true);
    setError("");
    try {
      const r = await postJSON<{ unbind_after: string }>(`${subURL}/devices/${id}/unbind`);
      if (r.status === 429) {
        const b = r.data;
        setError(b.unbind_after ? unbindAfterText(b.unbind_after) : t("sub.unbindFailed"));
      } else if (!r.ok) {
        setError(t("sub.unbindFailed"));
      }
      // The device is gone from the list (or the answer says why not): focus the heading
      // once the list is back, a button that no longer exists cannot keep it.
      opener.current = null;
      setConfirm(null);
      await reload();
      document.getElementById("devices-title")?.focus();
    } catch {
      setError(t("sub.unbindFailed"));
    } finally {
      setBusy(false);
    }
  };

  return { confirm, renaming, busy, error, ask, toggleRename, cancel: () => setConfirm(null), doneRenaming, unbind };
}

export type DeviceActions = ReturnType<typeof useDeviceActions>;
