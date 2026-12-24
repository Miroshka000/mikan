import { inspect } from "node:util";
import { describe } from "./error.ts";
import { redact } from "./secret.ts";

export type LogFields = Readonly<Record<string, unknown>>;

/** The journal: console is one, and so is anything with these four. */
export interface Logger {
  debug(message: string, fields?: LogFields): void;
  info(message: string, fields?: LogFields): void;
  warn(message: string, fields?: LogFields): void;
  error(message: string, fields?: LogFields): void;
}

const LEVELS = ["debug", "info", "warn", "error"] as const;

/** A line of text on stderr for each entry but those of debug. */
export function stderrLogger(): Logger {
  const line =
    (level: string) =>
    (message: string, fields: LogFields = {}): void => {
      const pairs = Object.entries(fields).map(([name, value]) => ` ${name}=${typeof value === "string" ? JSON.stringify(value) : inspect(value, { breakLength: Infinity })}`);
      process.stderr.write(`${new Date().toISOString()} ${level} ${message}${pairs.join("")}\n`);
    };
  return { debug: () => undefined, info: line("INFO"), warn: line("WARN"), error: line("ERROR") };
}

/**
 * to with the credentials the panel and the host gave the addon cut out of what goes into it, and
 * with the fields given in every entry.
 */
export function redacting(to: Logger, always: LogFields = {}): Logger {
  const entries = LEVELS.map((level) => [
    level,
    (message: string, fields?: LogFields): void => {
      const all = Object.entries({ ...always, ...fields }).map(([name, value]) => [name, clean(value)]);
      to[level](redact(message), Object.fromEntries(all) as LogFields);
    },
  ]);
  return Object.fromEntries(entries) as unknown as Logger;
}

/** A value as it is unless its text has a credential in it. */
function clean(value: unknown): unknown {
  if (value === null || typeof value === "number" || typeof value === "boolean" || value === undefined) return value;
  if (typeof value === "string") return redact(value);
  if (value instanceof Error) return redact(describe(value));
  const text = value instanceof Uint8Array ? new TextDecoder().decode(value) : inspect(value, { depth: Infinity, maxArrayLength: null, maxStringLength: null });
  const cleaned = redact(text);
  return cleaned === text ? value : cleaned;
}
