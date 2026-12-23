// Compiled by TestSDKTSCompiles next to a client whose API is named with reserved words.
import { Areas, type Caller, type Part } from "./api.js";

const seen: unknown[] = [];
const caller: Caller = {
  json: async (call) => seen.push(call) as never,
  raw: async () => ({ headers: new Headers(), body: new Uint8Array() }),
  send: async (call) => void seen.push(call),
};
const api = new Areas(caller);
const part: Part = { from: "a", class: "b", weight: 1 };

await api.accounts.actAccount("acc");
await api.thingParts.updatePart(1, "wheel", part);
await api.things.listThings({ from: "a", default: "b" });
await api.things.delete(1);
