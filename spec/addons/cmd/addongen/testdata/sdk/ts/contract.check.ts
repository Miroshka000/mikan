// Compiled by TestSDKTSCompiles next to the files addongen writes from the contract.
import { Areas, OPERATIONS, type Caller, type Operation, type OperationId, type UserView } from "./api.js";
import { CODES, KINDS, LANES, type Code, type Kind } from "./contract.js";
import type { EventData, EventType, Notice, Var } from "./events.js";

declare const caller: Caller;
const api = new Areas(caller);

export async function author(signal: AbortSignal): Promise<string | undefined> {
  const user: UserView | undefined = await api.users.extendUser(7, { days: 3 }, { key: "bonus", signal });
  await api.node.listNodes();
  // A value of an enumeration this SDK does not know is one more branch, not an error.
  if (user?.state === "a state of a later panel") return undefined;
  // @ts-expect-error a success may come without an answer
  const id: number = user.id;
  if (user === undefined) return String(id);
  // @ts-expect-error a request has its required fields
  await api.users.createUser({ tariff_id: 1 });
  // @ts-expect-error an operation that takes no Idempotency-Key takes no name of one
  await api.users.getUser(7, { key: "bonus" });
  // @ts-expect-error a field a grant may keep closed may be absent
  const name: string = user.name;
  return name;
}

export const handlers: { [T in EventType]?: (data: EventData[T]) => void } = {
  "payment.paid": (data) => void data.amount.minor,
};
export const words = (one: Var): string => (typeof one === "string" ? one : one.currency);
export const later: Notice["type"] = "a notice of a later panel";

export const op: Operation = OPERATIONS["poll-addon-inbox"];
export const id: OperationId = "get-addon-kv";
export const lane = (kind: Kind): number => LANES[KINDS[kind]].inFlight;
export const again = (code: Code): boolean => CODES[code];
