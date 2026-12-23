import { inspect } from "node:util";

const MASK = "***";

/** A credential. Whatever prints it, a template, JSON.stringify, console.log, prints a mask. */
export class Secret {
  readonly #value: string;

  constructor(value: string) {
    this.#value = value;
  }

  /** The value itself, for the one place it goes into. */
  reveal(): string {
    return this.#value;
  }

  toString(): string {
    return MASK;
  }

  toJSON(): string {
    return MASK;
  }

  [inspect.custom](): string {
    return MASK;
  }
}

/** The credentials the panel and the host give an addon. */
const TOKENS = /m(ab|at|bt)_[A-Za-z0-9_-]+/g;

/** text without the credentials in it: an error of a Telegram framework has the bot's token in its address. */
export function redact(text: string): string {
  return text.replace(TOKENS, MASK);
}
