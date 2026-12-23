import { readdirSync, readFileSync } from "node:fs";
import type { Text } from "../src/status.ts";

/** The scenarios shared by the SDKs of every language; the fields are documented in sdk/addon-go/internal/sdktest/scenario.go. */
export interface Case {
  name: string;
  manifest?: object;
  updates?: { update_id: number }[];
  session?: object;
  bundle?: string;
  external?: boolean;
  handlers?: Record<string, Action[]>;
  steps: Step[];
  stop_at_ms?: number;
  want?: { exit?: string; handled?: Record<string, number>; sessions?: number; end_ms?: [number, number] };
}

export interface Action {
  do?: Use[];
  calls?: ApiCall[];
  sleep_ms?: number;
  result?: unknown;
  error?: { code: string; retry?: boolean };
  fail?: boolean;
  panic?: boolean;
  problems?: { field: string; code: string; message?: Text }[];
  status?: "ok" | "warn" | "fail";
  from?: string;
  http?: { want?: Expect; status: number; headers?: Record<string, string>; body?: unknown };
}

export interface Use {
  settings?: Record<string, number | null>;
  can?: Record<string, boolean>;
  kv?: KvUse;
  fetch?: { method: string; url: string; headers?: Record<string, string>; body?: string; secrets?: string[]; status?: number; answer?: string };
  verify?: { secret: string; alg: string; data: string; mac: string; valid?: boolean };
  degraded?: { code: string; message?: Text };
  recovered?: string;
  subject?: string;
  linked?: number;
  error?: string;
}

export interface KvUse {
  op: "get" | "put" | "delete" | "incr" | "list" | "batch";
  key: string;
  value?: string;
  ttl_s?: number;
  if_absent?: boolean;
  if_version?: number;
  by?: number;
  batch?: KvUse[];
  want?: string;
  version?: number;
}

export interface ApiCall {
  op: { id: string; method: string; path: string; scope?: string; since?: string; rate?: string; idempotency?: true; interaction?: true; event?: true };
  body?: unknown;
  key?: string;
  times?: number;
  error?: string;
}

export interface Step {
  id?: string;
  expect: Expect;
  reply?: Reply;
  after?: string;
  at_ms?: [number, number];
  after_ms?: number;
  times?: number;
  rotate?: boolean;
  revokes?: boolean;
}

export interface Expect {
  method: string;
  path: string;
  headers?: Record<string, string | null>;
  body?: unknown;
}

export interface Reply {
  status?: number;
  headers?: Record<string, string>;
  body?: unknown;
  broken?: boolean;
}

const TESTDATA = new URL("../../../testdata/addons-v3/", import.meta.url);

/** The manifest of the cases of the whole SDK. */
export const readManifest = (): Record<string, unknown> => JSON.parse(readFileSync(new URL("manifests/valid/referrals.json", TESTDATA), "utf8")) as Record<string, unknown>;

/** Every case with the name of its file. */
export function readCases(): [string, Case][] {
  const dir = new URL("sdk/", TESTDATA);
  const files = readdirSync(dir).filter((name) => name.endsWith(".json"));
  return files.flatMap((file) => {
    const { cases } = JSON.parse(readFileSync(new URL(file, dir), "utf8")) as { cases: Case[] };
    return cases.map((c): [string, Case] => [`${file.replace(".json", "")}/${c.name}`, c]);
  });
}
