import { randomBytes } from "node:crypto";

/** The panel's limit on an Idempotency-Key. */
const KEY_MAX = 255;
/** Keeps a key's tail apart from the numbers, one of which opens the object of an event. */
const NAME = /^[A-Za-z_][A-Za-z0-9_.-]{0,63}$/;

/**
 * What an item of the queue, or an update of the bot's holder, lends the calls made while it is
 * handled: the family of their idempotency keys, the interaction and the id the panel knows the
 * item by. A redelivery gets Keys of its own, so its calls get the same keys again and the panel
 * answers them with what it did the first time.
 */
export class Keys {
  /** For the header Mikan-Item; "" for an update, which is no item of the queue. */
  readonly item: string;
  readonly interaction: string;
  readonly #prefix: string;
  /** The item is of the events lane. */
  readonly isEvent: boolean;
  #next: number;
  #eventAction = false;

  private constructor(prefix: string, item: string, interaction: string, isEvent = false) {
    this.#prefix = prefix;
    this.item = item;
    this.interaction = interaction;
    this.isEvent = isEvent;
    this.#next = isEvent ? 1 : 0;
  }

  /** An item of the events lane by its id in the feed. */
  static event(id: number, interaction: string): Keys {
    return new Keys(`evt:${id}`, String(id), interaction, true);
  }

  /** An item of any other lane. */
  static of(id: string, interaction: string): Keys {
    return new Keys(`item:${id}`, id, interaction);
  }

  /**
   * An update of Telegram. Its key names the update and not the interaction, which goes on from
   * update to update for half an hour: two taps would share a key.
   */
  static update(id: number, interaction: string): Keys {
    return new Keys(`upd:${id}`, "", interaction);
  }

  /**
   * A call no item asked for, which nothing brings again but its author. Under a name of his the key
   * is the same each time, and without one each call has a key of its own.
   */
  static outside(isNamed: boolean): Keys {
    return new Keys(isNamed ? "run" : `run:${randomBytes(16).toString("hex")}`, "", "");
  }

  /**
   * The key of the next call that needs one, or the one with the name given. byEvent: the
   * operation's scope takes the selector event, and the panel opens the event's object to the
   * number 0 alone. So 0 waits for the first such call, and the others count from 1.
   */
  take(byEvent: boolean, name?: string): string {
    if (name !== undefined && !NAME.test(name)) throw new Error("the key of a call is a letter or _ and up to 63 of A-Z a-z 0-9 _ . -");
    const key = `${this.#prefix}:${name ?? this.#number(byEvent)}`;
    if (key.length > KEY_MAX || !/^[!-~]*$/.test(key)) throw new Error("the id of the item makes no Idempotency-Key");
    return key;
  }

  #number(byEvent: boolean): number {
    if (this.isEvent && byEvent && !this.#eventAction) {
      this.#eventAction = true;
      return 0;
    }
    return this.#next++;
  }
}
