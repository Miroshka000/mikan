// The admin at his browser: the panel's window, the frame of an addon's page in it, and what each shows.
import { setTimeout as sleep } from "node:timers/promises";
import en from "../../web/src/i18n/en.json" with { type: "json" };

export const texts = en.addonPage;

const PATIENCE_MS = 20_000;
const LOOK_EVERY_MS = 20;

/** Waits until look gives something, and gives that. A window that is on its way elsewhere is looked at again. */
export async function until(what, look) {
  const end = Date.now() + PATIENCE_MS;
  for (let last; ; await sleep(LOOK_EVERY_MS)) {
    try {
      const seen = await look();
      if (seen) return seen;
      last = undefined;
    } catch (error) {
      last = error;
    }
    if (Date.now() > end) throw new Error(`${what}: not in ${PATIENCE_MS} ms`, { cause: last });
  }
}

export class Desk {
  /** page is a window of the browser, base the address of the admin panel. */
  constructor(page, base) {
    this.page = page;
    this.base = base;
  }

  static async open(context, base) {
    const page = await context.newPage();
    await page.setViewport({ width: 1280, height: 900 });
    return new Desk(page, base);
  }

  async goto(path) {
    try {
      await this.page.goto(this.base + path);
    } catch (error) {
      // Firefox now and then aborts a navigation with NS_BINDING_ABORTED, the first one of a suite
      // among them: it is asked once more.
      if (!String(error?.message).includes("NS_BINDING_ABORTED")) throw error;
      await this.page.goto(this.base + path);
    }
  }

  async login(username, password) {
    await this.goto("login");
    await this.page.evaluate(() => localStorage.setItem("mikan.lang", "en"));
    await this.goto("login");
    await until("the way in", () => this.page.$("#login-user"));
    await this.page.type("#login-user", username);
    await this.page.type("#login-pass", password);
    await this.page.keyboard.press("Enter");
    await until("the panel after the login", async () => (await this.place()).screen !== "login");
  }

  /** Where the window is, below the secret path. */
  async place() {
    const { pathname, search } = await this.page.evaluate(() => ({ pathname: location.pathname, search: location.search }));
    return { screen: pathname.slice(new URL(this.base).pathname.length), search: new URLSearchParams(search) };
  }

  /** A request of the panel's own page, with the admin's session. */
  async api(method, path, body) {
    const answer = await this.page.evaluate(async (method, path, body) => {
      const me = await (await fetch("api/v1/auth/me")).json();
      const headers = { "Content-Type": "application/json", "X-CSRF-Token": me.csrf_token };
      const response = await fetch(`api/v1/${path}`, { method, headers, ...(body && { body }) });
      return { status: response.status, text: await response.text() };
    }, method, path, body && JSON.stringify(body));
    if (answer.status >= 300) throw new Error(`${method} ${path}: ${answer.status} ${answer.text}`);
    return answer.text && JSON.parse(answer.text);
  }

  text() {
    return this.page.evaluate(() => document.body.innerText);
  }

  hasFrame() {
    return this.page.evaluate(() => document.querySelector("iframe") !== null);
  }

  frameURL() {
    return this.page.evaluate(() => document.querySelector("iframe").src);
  }

  /** Waits for a text of the panel's own on the screen. */
  async sees(text) {
    await until(`"${text}" on the screen`, async () => (await this.text()).includes(text));
  }

  /** Opens the page of an addon at its address, and waits until it is ready. */
  async openAddon(name) {
    await this.goto(`addons/app/${name}`);
    await this.ready();
  }

  /** Opens the page of an addon as the admin does, within the window he is in. */
  async openFromMenu(name) {
    await this.clickLink(`/addons/app/${name}`);
    await this.ready();
  }

  async clickLink(path) {
    await (await until(`a link to ${path}`, () => this.page.$(`nav a[href*="${path}"]`))).click();
  }

  ready() {
    return this.noted("ready");
  }

  async frame() {
    const element = await this.page.$("iframe");
    return element?.contentFrame();
  }

  /** All the page in the frame has written down of a kind. */
  async notes(what) {
    const log = await (await this.frame()).evaluate(() => document.getElementById("log")?.textContent ?? "");
    return log.split("\n").filter(Boolean).map((line) => JSON.parse(line)).filter(([kind]) => kind === what).map(([, value]) => value);
  }

  /** The first the page writes down of a kind, once it has. */
  async noted(what) {
    const [first] = await until(`the page's word of ${what}`, async () => {
      const notes = await this.notes(what);
      return notes.length > 0 && notes;
    });
    return first;
  }

  /** A click of the mouse in the frame, which the browser takes for the admin's. */
  async press(id) {
    await (await (await this.frame()).$(`#${id}`)).click();
  }

  /** The panel's dialog, once there is one that has the text. */
  dialog(text) {
    return until(`a dialog with "${text}"`, () => this.page.evaluate((text) => {
      const shown = document.querySelector('[role="dialog"]')?.innerText;
      return shown?.includes(text) && shown;
    }, text));
  }

  hasDialog() {
    return this.page.evaluate(() => document.querySelector('[role="dialog"]') !== null);
  }

  /** Clicks a button of the panel's own by its name, once it may be clicked. */
  async click(name) {
    const button = await until(`the button "${name}"`, async () => {
      const found = await this.page.evaluateHandle((name) => [...document.querySelectorAll("button")].find((b) => b.innerText.trim() === name && !b.disabled && !document.body.inert), name);
      return found.asElement();
    });
    await button.click();
  }

  /** Whether the panel takes no clicks and no typing now. */
  isPaused() {
    return this.page.evaluate(() => document.body.inert);
  }
}
