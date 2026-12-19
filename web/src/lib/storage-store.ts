// Tiny browser-persisted store backed by localStorage and React's useSyncExternalStore.
import { useSyncExternalStore } from "react";

export function createStorageStore<T>(key: string, fallback: T, normalize: (raw: unknown) => T) {
  let cached: T | null = null;
  const listeners = new Set<() => void>();

  const read = (): T => {
    try {
      const raw = localStorage.getItem(key);
      return raw ? normalize(JSON.parse(raw)) : normalize(null);
    } catch {
      return normalize(null);
    }
  };

  const emit = () => {
    for (const fn of listeners) fn();
  };

  const get = (): T => {
    if (cached === null) cached = read();
    return cached;
  };

  const set = (next: T, remove?: boolean): T => {
    const norm = normalize(next);
    cached = norm;
    try {
      if (remove) localStorage.removeItem(key);
      else localStorage.setItem(key, JSON.stringify(norm));
    } catch {
      // private mode or storage quota
    }
    emit();
    return norm;
  };

  const reset = (): T => set(fallback, true);

  const subscribe = (cb: () => void): (() => void) => {
    listeners.add(cb);
    const onStorage = (e: StorageEvent) => {
      if (e.key === key) {
        cached = read();
        cb();
      }
    };
    if (typeof window !== "undefined") window.addEventListener("storage", onStorage);
    return () => {
      listeners.delete(cb);
      if (typeof window !== "undefined") window.removeEventListener("storage", onStorage);
    };
  };

  return {
    get,
    set,
    reset,
    use: (): T => useSyncExternalStore(subscribe, get, () => fallback),
    reloadForTest: () => {
      cached = null;
    },
  };
}
