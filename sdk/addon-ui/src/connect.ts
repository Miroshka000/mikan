// How the page meets the panel: init comes to the window once, right after the page has loaded, and
// brings the port. Whoever holds the port speaks for the addon, so only the window around the frame
// may give it, and only once.
import { Bridge, isObject } from "./bridge.js";
import { refusal } from "./error.js";
import { BRIDGE_VERSION } from "./gen/bridge.js";
import { Panel, type Opening } from "./panel.js";
import { applyLook, readLook } from "./theme.js";

/** How long after its load a page waits for init: the panel sends it at once. */
const INIT_WAIT_MS = 10_000;

/** The panel, once its init is here. The listener is set as this file loads: init does not wait for connect(). */
const arrived = typeof window === "undefined" ? undefined : awaitInit(window);
// connect() tells of a failure; a page that has not called it yet is no unhandled one.
arrived?.catch(() => undefined);

/** The panel around this page. Rejects with a PanelError when there is none: the page is open by itself, or came too late for init. */
export function connect(): Promise<Panel> {
  if (!arrived || window.parent === window) return Promise.reject(refusal("network", "the page is not in a frame of the panel"));
  return new Promise((resolve, reject) => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const wait = () => {
      timer = setTimeout(() => reject(refusal("network", "no init from the panel: load this script from index.html, not later")), INIT_WAIT_MS);
    };
    if (document.readyState === "complete") wait();
    else window.addEventListener("load", wait, { once: true });
    arrived.then(resolve, reject).finally(() => {
      window.removeEventListener("load", wait);
      clearTimeout(timer);
    });
  });
}

function awaitInit(page: Window): Promise<Panel> {
  return new Promise((resolve, reject) => {
    const onMessage = ({ source, data, ports }: MessageEvent<unknown>) => {
      const [port] = ports;
      if (source !== page.parent || source === page || !isObject(data) || data.type !== "init" || !port || ports.length !== 1) return;
      page.removeEventListener("message", onMessage);
      if (data.bridge === BRIDGE_VERSION) resolve(open(data, port, page.document.documentElement));
      else reject(refusal("unsupported", `the panel speaks version ${String(data.bridge)} of the bridge, this page ${BRIDGE_VERSION}`));
    };
    page.addEventListener("message", onMessage);
  });
}

function open(init: Record<string, unknown>, port: MessagePort, root: HTMLElement): Panel {
  const look = readLook(init);
  applyLook(look, root);
  const bridge = new Bridge(port, (data) => {
    const changed = readLook(data);
    applyLook(changed, root);
    panel.update(changed);
  });
  const panel = new Panel(bridge, readOpening(init), look);
  return panel;
}

function readOpening({ page, role, caps }: Record<string, unknown>): Opening {
  return {
    page: typeof page === "string" ? page : undefined,
    role: role === "owner" || role === "support" ? role : undefined,
    caps: Array.isArray(caps) ? caps.filter((cap) => typeof cap === "string") : [],
  };
}
