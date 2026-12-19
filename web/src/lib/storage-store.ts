// Tiny browser-persisted store backed by localStorage and React's useSyncExternalStore.
import { useSyncExternalStore } from "react";

export function createStorageStore<T>(key: string, fallback: T, normalize: (raw: unknown) => T) {
  let cached: T | null = null;
  let lastRaw: string | null | undefined = undefined;
  const listeners = new Set<() => void>();

  const readRaw = (): string | null => {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  };

  const parseRaw = (raw: string | null): T => {
    try {
      return raw ? normalize(JSON.parse(raw)) : normalize(null);
    } catch {
      return normalize(null);
    }
  };

  const read = (): T => {
    const raw = readRaw();
    lastRaw = raw;
    return parseRaw(raw);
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
      if (remove) {
        localStorage.removeItem(key);
        lastRaw = null;
      } else {
        const serialized = JSON.stringify(norm);
        localStorage.setItem(key, serialized);
        lastRaw = serialized;
      }
    } catch {
      // private mode or storage quota
    }
    emit();
    return norm;
  };

  const reset = (): T => set(fallback, true);

  const subscribe = (cb: () => void): (() => void) => {
    if (listeners.size === 0) {
      const raw = readRaw();
      if (raw !== lastRaw) {
        lastRaw = raw;
        cached = parseRaw(raw);
      }
    }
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
      lastRaw = undefined;
    },
  };
}
