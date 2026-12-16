// the addons-v3/runtime docs: one key per mutating call, stable across redelivery of the same work item.
// The SDK form is itx:<interaction>:<n>; the holder uses the Telegram update_id instead,
// because getUpdates redelivers an unconfirmed update with the same id.
export class IdempotencyKeys {
  readonly #prefix: string;
  #n = 0;

  constructor(prefix: string) {
    this.#prefix = prefix;
  }

  next(): string {
    return `${this.#prefix}:${this.#n++}`;
  }
}
