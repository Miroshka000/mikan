import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { asideWith, backFrom, buyerEmail, remember, savedCheckout, settle } from "./browser-checkout";

const root = "https://store.example/sub/shop";
const purchase = { key: "a".repeat(64), subToken: "", reference: "c".repeat(64) };
const renewal = { key: "b".repeat(64), subToken: "subscription-token", reference: "d".repeat(64) };

beforeEach(() => {
  const entries = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    get length() { return entries.size; },
    key: (index: number) => [...entries.keys()][index] ?? null,
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => { entries.set(key, value); },
    removeItem: (key: string) => { entries.delete(key); },
  });
});

afterEach(() => vi.unstubAllGlobals());

test("a purchase and a renewal can both be recovered, including from a provider return", () => {
  expect(remember(root, purchase)).toBe(true);
  expect(remember(root, renewal)).toBe(true);
  expect(savedCheckout(root, "")).toMatchObject(purchase);
  expect(savedCheckout(root, renewal.subToken)).toMatchObject(renewal);
  expect(savedCheckout(root, "", renewal.reference)).toMatchObject(renewal);
  expect(savedCheckout(root, "", "unknown")).toBeNull();

  remember(root, renewal, "clear");
  expect(savedCheckout(root, "")).toMatchObject(purchase);
  expect(savedCheckout(root, renewal.subToken)).toBeNull();
});

test("concurrent purchases keep separate keys and provider return references", () => {
  const second = { key: "e".repeat(64), subToken: "", reference: "f".repeat(64) };
  expect(remember(root, { ...purchase, reference: undefined })).toBe(true);
  expect(remember(root, { ...second, reference: undefined })).toBe(true);
  expect(remember(root, second, "update")).toBe(true);
  expect(remember(root, purchase, "update")).toBe(true);
  expect(savedCheckout(root, "", purchase.reference)).toMatchObject(purchase);
  expect(savedCheckout(root, "", second.reference)).toMatchObject(second);

  remember(root, purchase, "clear");
  expect(savedCheckout(root, "", purchase.reference)).toBeNull();
  expect(savedCheckout(root, "")).toMatchObject(second);
});

test("a blocked storage write is reported to the caller without throwing", () => {
  vi.spyOn(localStorage, "setItem").mockImplementation(() => { throw new Error("storage denied"); });
  expect(remember(root, purchase)).toBe(false);
});

const HOUR = 3_600_000;
const start = Date.UTC(2026, 11, 7, 12);
const stored = () => Array.from({ length: localStorage.length }, (_, i) => localStorage.key(i));

test("a checkout is forgotten two days after it started, even one never paid", () => {
  remember(root, purchase, "start", start);
  expect(savedCheckout(root, "", null, start + 47 * HOUR)).toMatchObject(purchase);
  expect(savedCheckout(root, "", purchase.reference, start + 49 * HOUR)).toBeNull();
  expect(stored()).toEqual([]);
});

test("an applied checkout is kept a quarter of an hour after its link first showed, not longer", () => {
  remember(root, purchase, "start", start);
  const done = start + HOUR;
  settle(root, purchase, { status: "applied" }, done);
  // Shown again (a reload) it is not kept longer.
  settle(root, purchase, { status: "applied" }, done + 10 * 60_000);
  expect(savedCheckout(root, "", purchase.reference, done + 14 * 60_000)).toMatchObject(purchase);
  expect(savedCheckout(root, "", purchase.reference, done + 16 * 60_000)).toBeNull();
  expect(stored()).toEqual([]);
});

test("a checkout that ended otherwise is forgotten at once; one whose invoice can be asked again stays", () => {
  remember(root, purchase, "start", start);
  remember(root, renewal, "start", start);
  settle(root, renewal, { status: "failed", retryable: true }, start + HOUR);
  settle(root, renewal, { status: "pending" }, start + HOUR);
  expect(savedCheckout(root, renewal.subToken, null, start + HOUR)).toMatchObject(renewal);
  for (const status of ["failed", "expired", "refunded", "missing"]) {
    remember(root, purchase, "start", start);
    settle(root, purchase, { status }, start + HOUR);
    expect(savedCheckout(root, "", purchase.reference, start + HOUR)).toBeNull();
  }
});

test("the buyer's address needs a dot in its domain, as the panel asks", () => {
  for (const s of ["buyer@example.com", "a.b+tag@mail.example.co.uk", "x@почта.рф"]) expect(buyerEmail(s), s).toBe(true);
  for (const s of ["fdsf@af", "buyer@gmail", "buyer@example.", "buyer@.com", "buyer@example..com", "buyer", "@example.com", "buyer@exam ple.com"]) {
    expect(buyerEmail(s), s).toBe(false);
  }
});

test("an order that gives way to another waits aside once, and comes back once the other is done", () => {
  const a = { key: "1".repeat(64), subToken: "" };
  const b = { key: "2".repeat(64), subToken: "" };
  const c = { key: "3".repeat(64), subToken: "" };
  let aside = asideWith([], a, b);
  expect(aside).toEqual([a]);
  expect(asideWith(aside, a, b)).toEqual([a]);
  expect(asideWith(aside, null, b)).toEqual([a]);
  expect(asideWith(aside, b, b)).toEqual([a]);
  aside = asideWith(aside, b, c);
  expect(aside).toEqual([a, b]);
  // C done: the last set aside comes back, the first still waits.
  expect(backFrom(aside, c, null)).toEqual({ back: b, aside: [a] });
  // An order the browser saved comes first, and leaves the list.
  expect(backFrom(aside, c, a)).toEqual({ back: a, aside: [b] });
  // The order cleared is never given back.
  expect(backFrom([a], a, null)).toEqual({ back: null, aside: [] });
  expect(backFrom([], null, null)).toEqual({ back: null, aside: [] });
});
