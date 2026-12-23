// The panel around the page, for the tests: the window of a frame, and the panel's end of the port.
import type { connect as Connect, PanelError as PanelErrorOf } from "../dist/index.js";

export type Sent = Record<string, unknown> & { type: string; id: number };
export type Refused = InstanceType<typeof PanelErrorOf>;

const MODULE = new URL("../dist/addon-ui.js", import.meta.url).href;
/** An init of the panel. */
export const INIT = {
  type: "init",
  bridge: 3,
  page: "main",
  context: {},
  lang: "en",
  theme: { scheme: "dark", tokens: { bg: "#0d1118", surface_soft: "#1b232e" } },
  role: "owner",
  caps: ["rpc", "toast"],
};

let loads = 0;

/** A page in a frame that has loaded the built package anew. */
export async function openPage() {
  const styles = new Map<string, string>();
  const style = { colorScheme: "", setProperty: (name: string, value: string) => void styles.set(name, value), removeProperty: (name: string) => void styles.delete(name) };
  const root = { lang: "", style };
  const parent = {};
  const window = Object.assign(new EventTarget(), { parent, document: { documentElement: root, readyState: "loading" } });
  Object.assign(globalThis, { window, document: window.document });
  loads += 1;
  const { connect } = (await import(`${MODULE}?load=${loads}`)) as { connect: typeof Connect };
  const post = (data: unknown, { source = parent, ports = [] }: { source?: object; ports?: MessagePort[] } = {}) =>
    window.dispatchEvent(Object.assign(new Event("message"), { data, source, ports }));
  return { connect, post, window, root, styles };
}

/** The panel's end of a port: what the page has sent, and how to answer it. */
export class PanelEnd {
  readonly sent: Sent[] = [];
  readonly #channel = new MessageChannel();
  #listening: (() => void)[] = [];

  constructor() {
    this.#channel.port1.onmessage = ({ data }: MessageEvent<Sent>) => {
      this.sent.push(data);
      for (const listener of this.#listening.splice(0)) listener();
    };
  }

  get port(): MessagePort {
    return this.#channel.port2;
  }

  /** The first count messages, once they are here. */
  async heard(count: number): Promise<Sent[]> {
    while (this.sent.length < count) await new Promise<void>((resolve) => this.#listening.push(resolve));
    return this.sent;
  }

  say(data: object): void {
    this.#channel.port1.postMessage(data);
  }

  answer({ type, id }: Sent, fields: object): void {
    this.say({ type: `${type}.result`, id, ...fields });
  }

  close(): void {
    this.#channel.port1.close();
  }
}

/** A page the panel has connected. */
export async function connected(init: object = {}) {
  const page = await openPage();
  const end = new PanelEnd();
  page.post({ ...INIT, ...init }, { ports: [end.port] });
  return { ...page, end, panel: await page.connect() };
}
