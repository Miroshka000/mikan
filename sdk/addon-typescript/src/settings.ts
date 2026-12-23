import { operation, type Client, type Work } from "./client.ts";
import { Pulse } from "./time.ts";

/** The values of the addon's form as the admin saved them. A field he left empty is not among them. */
export interface Saved {
  readonly values: Readonly<Record<string, unknown>>;
  /** The secrets the admin has entered. */
  readonly secrets: ReadonlySet<string>;
}

const NOTHING: Saved = { values: Object.freeze({}), secrets: new Set() };

/** Keeps the settings in force. They are read once and then after each change, which the panel tells by settings.changed. */
export class SettingsStore {
  readonly #client: Client;
  /** The addon has a form or secrets: there is something to read. */
  readonly #any: boolean;
  #saved = NOTHING;
  /** Of the settings in force: they are out of date. */
  #stale: boolean;
  #reading = false;
  readonly #read = new Pulse();

  constructor(client: Client, any: boolean) {
    this.#client = client;
    this.#any = any;
    this.#stale = any;
  }

  /** The settings read last. */
  get current(): Saved {
    return this.#saved;
  }

  /** Has the next handler read the settings anew. */
  forget(): void {
    this.#stale = this.#any;
  }

  /** The settings in force as they are now, for one handler: they do not change under it. */
  async load(work: Work): Promise<Saved> {
    while (this.#stale || this.#reading) {
      if (this.#reading) {
        await this.#read.wait(work.scope.signal);
        continue;
      }
      this.#reading = true;
      this.#stale = false; // a change from here on may be missed by this reading, and sets it again
      try {
        const answer = await this.#client.json(work, { op: operation("get-addon-settings") });
        const secrets = Object.entries((answer["secrets"] ?? {}) as Record<string, { set?: boolean }>);
        this.#saved = {
          values: Object.freeze({ ...(answer["values"] as object | undefined) }),
          secrets: new Set(secrets.filter(([, secret]) => secret.set).map(([name]) => name)),
        };
      } catch (err) {
        this.#stale = true;
        throw err;
      } finally {
        this.#reading = false;
        this.#read.fire();
      }
    }
    return this.#saved;
  }
}
