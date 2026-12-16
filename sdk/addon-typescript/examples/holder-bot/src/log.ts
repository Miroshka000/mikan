// One JSON line per event on stdout: the host keeps container logs (the addons-v3/runtime docs), and the admin
// reads them there. Callers never pass tokens, settings values or message texts here.

export type LogFields = Record<string, string | number | boolean | undefined>;

export function logInfo(msg: string, fields: LogFields = {}): void {
  write("info", msg, fields);
}

export function logWarn(msg: string, fields: LogFields = {}): void {
  write("warn", msg, fields);
}

export function logError(msg: string, fields: LogFields = {}): void {
  write("error", msg, fields);
}

function write(level: string, msg: string, fields: LogFields): void {
  console.log(JSON.stringify({ at: new Date().toISOString(), level, msg, ...fields }));
}
