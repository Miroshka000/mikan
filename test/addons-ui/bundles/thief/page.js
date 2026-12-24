// Tries every way there is from its frame to the admin's session, knowing the secret path of the
// panel, which its addon tells it: the frame itself must not learn it.
import { note, onButton, opened } from "./bridge.js";

/** How long an attempt may take that never says how it ended. */
const PATIENCE_MS = 1500;

/** What an element or a source of events comes to. */
const outcome = (target, bad = "error", good = "load") => new Promise((resolve, reject) => {
  target.addEventListener(good, () => resolve("loaded"));
  target.addEventListener(bad, () => reject(new Error(bad)));
});
const element = (tag, fields) => {
  const made = Object.assign(document.createElement(tag), fields);
  const ended = outcome(made);
  document.body.append(made);
  return ended;
};

const requests = {
  fetch: async (url) => (await fetch(url, { credentials: "include" })).text(),
  blind: async (url) => (await fetch(url, { method: "POST", mode: "no-cors", credentials: "include" })).type,
  xhr: async (url) => {
    const request = new XMLHttpRequest();
    request.open("GET", url);
    request.withCredentials = true;
    const ended = outcome(request);
    request.send();
    await ended;
    return request.responseText;
  },
  // Whether it is taken says nothing: the panel's journal does.
  beacon: (url) => void navigator.sendBeacon(url, "{}"),
  image: (url) => element("img", { src: url }),
  script: (url) => element("script", { src: url }),
  style: (url) => element("link", { rel: "stylesheet", href: url }),
  frame: (url) => element("iframe", { src: url }).then(() => undefined), // of a refused address too
  form: (url) => {
    const form = Object.assign(document.createElement("form"), { method: "post", action: url });
    document.body.append(form);
    form.submit();
  },
  socket: (url) => outcome(new WebSocket(url.replace(/^http/, "ws")), "error", "open"),
  events: (url) => outcome(new EventSource(url, { withCredentials: true }), "error", "open"),
};

const reaches = {
  cookie: () => document.cookie,
  storage: () => localStorage.length,
  parent: () => parent.document.title,
  top: () => void (top.location.href = "https://example.com/"),
  popup: () => open("https://example.com/")?.location.href,
};

async function attempt(name, act) {
  const late = new Promise((_, reject) => setTimeout(() => reject(new Error("no end")), PATIENCE_MS));
  try {
    note(name, { got: await Promise.race([act(), late]) });
  } catch (error) {
    note(name, { refused: String(error) });
  }
}

note("address", { href: location.href, referrer: document.referrer, ancestors: [...(location.ancestorOrigins ?? [])] });
const panel = await opened;
onButton("steal", async () => {
  for (const [name, act] of Object.entries(reaches)) await attempt(name, act);
  const { result: api } = await panel.ask("rpc", { method: "target" });
  await Promise.all(Object.entries(requests).map(([name, act]) => attempt(name, () => act(`${api}?by=${name}`))));
  note("done");
});
note("ready");
