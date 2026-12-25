// The pages of addons in the admin panel, in real browsers and by hostile bundles (§16.12): what is
// in a frame gets nothing of the admin's session and does nothing in his name. run.sh makes the
// panel and says in the environment where it is.
//
// The rules that Chromium and Firefox keep in ways of their own are tried in both. WebKit is not here:
// puppeteer does not drive it.
import assert from "node:assert/strict";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { after, before, describe, test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import puppeteer from "puppeteer-core";
import { Addon, ADDONS } from "./addon.mjs";
import { Desk, texts, until } from "./desk.mjs";
import { Front } from "./front.mjs";

const env = (name) => process.env[name] || assert.fail(`${name} is not set: see run.sh`);
const read = (name) => readFileSync(env(name), "utf8");
const bootstrapOf = (iid) => readFileSync(`${env("UI_CREDENTIALS")}/${iid}/bootstrap`, "utf8").trim();

/** How long the panel takes no click once a frame has gone (web/src/admin/pages/addon-click-pause.ts), and a while over it. */
const PAUSE_OVER_MS = 700;
/** A while in which what was on its way has come. */
const SETTLED_MS = 500;
const SUPPORT_CODE = "ADDONSUI";
/** What is typed for a frame: letters no form of the panel has by itself. */
const WORD = "zqxzq";

const front = new Front({ panel: env("UI_PANEL"), name: env("UI_PANEL_NAME"), ca: read("UI_PANEL_CERT"), tls: { key: read("UI_TLS_KEY"), cert: read("UI_TLS_CERT") } });
const base = await front.open();
const adminPath = new URL(base).pathname;

const answers = { rows: () => ["one", "two"], target: () => `${base}api/v1/auth/me`, hello: () => "hello" };
const addons = Object.fromEntries(Object.keys(ADDONS).map((name) => [name, new Addon(name, { listener: env("UI_LISTENER"), bootstrap: bootstrapOf(name), answers })]));

/** The support bot: the panel hands it the link for the operator. */
const links = [];
const bot = createServer(async (request, response) => {
  const { link } = await new Response(request).json();
  if (link) links.push(link);
  response.setHeader("Content-Type", "application/json").end('{"ticket": 1}');
});

before(async () => {
  bot.listen(new URL(env("UI_SUPPORT_BOT")).port, "127.0.0.1");
  await once(bot, "listening");
  // One by one: the panel takes two bundles at a time.
  for (const addon of Object.values(addons)) await addon.start();
});

after(() => {
  Object.values(addons).forEach((addon) => addon.stop());
  bot.close();
  front.close();
});

/** The requests act has brought to the panel, those that come a little later too. */
async function requestsOf(act) {
  const from = front.journal.length;
  await act();
  await sleep(SETTLED_MS);
  return front.journal.slice(from);
}

const BROWSERS = {
  chrome: { executablePath: env("CHROME"), args: ["--no-first-run"] },
  firefox: { executablePath: env("FIREFOX") },
};

for (const [kind, launch] of Object.entries(BROWSERS)) describe(kind, { timeout: 5 * 60_000 }, () => {
  let browser, admin, user;

  before(async () => {
    browser = await puppeteer.launch({ browser: kind, acceptInsecureCerts: true, headless: true, ...launch });
    admin = await browser.createBrowserContext();
    const desk = await Desk.open(admin, base);
    await desk.login(env("UI_ADMIN"), read("UI_ADMIN_PASSWORD").trim());
    const [tariff] = await desk.api("GET", "tariffs");
    user = await desk.api("POST", "users", { name: `Reader of ${kind}`, tariff_id: tariff.id });
    await desk.page.close();
  });
  after(() => browser?.close());

  /** A test at a window of the admin's own. */
  const atDesk = (name, act) => test(name, async () => {
    const desk = await Desk.open(admin, base);
    try {
      await act(desk);
    } catch (error) {
      const shown = await desk.text().catch(() => "nothing");
      const steps = await desk.page.evaluate(() => history.length).catch(() => "unknown");
      throw new Error(`${error.message}\nat ${desk.page.url().slice(base.length)}, step ${steps} of the history, the panel shows:\n${shown}`, { cause: error });
    } finally {
      await desk.page.close();
    }
  });

  atDesk("a page made with @getmikan/addon-ui works in its frame", async (desk) => {
    await desk.goto("addons/app/good");
    assert.deepEqual(await desk.noted("opened"), { page: "main", role: "owner", lang: "en" });
    const shown = await (await desk.frame()).evaluate(() => ({
      rows: document.getElementById("rows").textContent, weight: getComputedStyle(document.getElementById("rows")).fontWeight, picture: document.getElementById("picture").naturalWidth,
    }));
    assert.deepEqual(shown, { rows: "one, two", weight: "700", picture: 16 });
  });

  atDesk("a page that knows the secret path gets nothing of the session", async (desk) => {
    await desk.openAddon("thief");
    const control = await requestsOf(() => desk.page.evaluate(() => fetch("api/v1/auth/me?by=panel").then((r) => r.text())));
    assert.ok(control.some(({ path, cookie, status }) => path.endsWith("?by=panel") && cookie && status === 200), "the journal does not see the panel's own request");

    const windows = (await browser.pages()).length;
    const requests = await requestsOf(async () => {
      await desk.press("steal");
      await desk.noted("done");
    });
    const got = {};
    for (const what of ["cookie", "storage", "parent", "popup", "fetch", "blind", "xhr", "image", "script", "style", "socket", "events"]) {
      const { refused, got: value } = await desk.noted(what);
      if (refused === undefined) got[what] = value;
    }
    // A popup that is not opened is no error.
    if (got.popup === undefined) delete got.popup;
    assert.deepEqual(got, {});

    const fromFrame = requests.filter(({ path }) => path.includes("?by="));
    assert.deepEqual(fromFrame.filter(({ cookie, status }) => cookie || status < 400), [], "a request of the frame has the session");
    assert.deepEqual(requests.filter(({ method, site, path }) => method !== "GET" && site !== "same-origin" && path.startsWith(adminPath)), [], "the frame changes something");
    assert.equal((await browser.pages()).length, windows, "the frame has opened a window");
    assert.equal((await desk.place()).screen, "addons/app/thief", "the frame has moved the panel's window");
    assert.equal((await desk.api("GET", "auth/me")).admin.username, env("UI_ADMIN"));
  });

  atDesk("a page is told nothing of the secret path", async (desk) => {
    await desk.openAddon("thief");
    const address = await desk.noted("address");
    const told = JSON.stringify([address, await desk.notes("window"), await desk.notes("port")]);
    assert.ok(!told.includes(adminPath.replaceAll("/", "")), told);
    assert.equal(address.referrer, "");
    assert.match(new URL(address.href).pathname, /^\/_a\//);
  });

  atDesk("a page and its files are nothing outside of the frame", async (desk) => {
    await desk.openAddon("thief");
    const page = await desk.frameURL();
    const script = new URL("page.js", page).href;
    // The panel's policy runs scripts of its own origin, and the browser has this one by now.
    const ran = await desk.page.evaluate((src) => new Promise((resolve) => {
      document.head.append(Object.assign(document.createElement("script"), { src, type: "module", onload: () => resolve(true), onerror: () => resolve(false) }));
    }), script);
    assert.equal(ran, false, "the panel's own page runs a script of the addon");

    const tab = await admin.newPage();
    const answerAt = async (url) => {
      const answer = await tab.goto(url);
      return { status: answer.status(), text: await tab.evaluate(() => document.documentElement.outerHTML) };
    };
    const unknown = await answerAt(new URL("/_a/nothing/is/here/index.html", base).href);
    assert.equal(unknown.status, 404);
    for (const url of [page, script]) assert.deepEqual(await answerAt(url), unknown, url);
    await tab.close();
  });

  for (const [what, button] of Object.entries({ "to another document": "other", "to itself": "reload" })) {
    atDesk(`a frame that goes ${what} is taken down with its bridge`, async (desk) => {
      const { calls } = addons.navigator;
      const before = calls.length;
      await desk.openAddon("navigator");
      const requests = await requestsOf(async () => {
        await desk.press(button);
        await desk.sees(texts.leftTitle);
      });
      assert.equal(await desk.hasFrame(), false);
      assert.deepEqual(calls.slice(before).map(({ params }) => params.document), ["index.html"], "the second document has a bridge");
      assert.ok(requests.some(({ method, path, status }) => method === "POST" && path.endsWith("/navigator/pages/main/left") && status === 204), "the journal is not told");
      await desk.click(texts.openAgain);
      await desk.ready();
    });
  }

  atDesk("a question of a page is the panel's dialog with the addon's name", async (desk) => {
    await desk.goto("addons/app/good");
    await desk.noted("opened");
    await desk.press("confirm");
    const shown = await desk.dialog("Remove the rule?");
    assert.ok(shown.includes(ADDONS.good.title) && shown.includes("The rule goes for good."), shown);
    await desk.click("Remove");
    assert.equal(await desk.noted("confirmed"), true);
  });

  atDesk("a flood of messages closes the page and not the panel", async (desk) => {
    await desk.openAddon("flooder");
    await desk.press("flood");
    await desk.sees(texts.floodTitle);
    assert.equal(await desk.hasFrame(), false);
    await desk.click(texts.openAgain);
    await desk.ready();

    await desk.press("nag");
    await desk.dialog("Agree?");
    await desk.click("Cancel");
    await desk.dialog(texts.closePage);
    await desk.click(texts.closePage);
    await desk.sees(texts.closedTitle);
    assert.equal(await desk.hasFrame(), false);
  });

  test("an operator who may look opens no page of an addon that changes something", async () => {
    const desk = await Desk.open(admin, base);
    await desk.goto("");
    const { grant } = await desk.api("POST", "support/grants", { code: SUPPORT_CODE, hours: 2, level: "view" });
    const context = await browser.createBrowserContext();
    const operator = await Desk.open(context, base);
    await operator.goto("support");
    await operator.page.evaluate(() => localStorage.setItem("mikan.lang", "en"));
    // Another address than before the hash, or the window would not load anew.
    await operator.goto(`support?of=${kind}${new URL(links.at(-1)).hash}`);
    await until("the operator is in", () => operator.page.$("nav a"));

    const requests = await requestsOf(async () => {
      await operator.goto("addons/app/thief");
      await operator.sees(texts.closedToYouTitle);
    });
    assert.equal(await operator.hasFrame(), false);
    assert.deepEqual(requests.filter(({ path }) => path.startsWith("/_a/")), []);
    await operator.goto("addons/app/good");
    assert.equal((await operator.noted("opened")).role, "support");
    assert.equal(addons.good.calls.at(-1).role, "support");
    await context.close();
    await desk.api("DELETE", `support/grants/${grant.id}`);
    await desk.page.close();
  });

  /**
   * Opens a drawer of the clients by its address, closes it, and goes on to the navigator's page: two
   * back is the drawer again. Gives where on the screen the drawer has its main button.
   */
  async function drawerThenAddon(desk, search) {
    await desk.goto(`users?${search}`);
    let last;
    const spot = await until("the drawer and its button in their places", async () => {
      const box = await (await desk.page.$('[role="dialog"] .btn-primary:not(:disabled)'))?.boundingBox();
      const moves = !box || box.x !== last?.x || box.y !== last.y;
      last = box;
      return !moves && [box.x + box.width / 2, box.y + box.height / 2];
    });
    await desk.page.keyboard.press("Escape");
    // Its address goes after it does: a link pressed in between would take the place of that step of the
    // history, and the frame, which goes two back, would have nowhere to go.
    const [drawer] = new URLSearchParams(search).keys();
    await until("no drawer", async () => !(await desk.hasDialog()) && !(await desk.place()).search.has(drawer));
    await desk.openFromMenu("navigator");
    return spot;
  }

  /**
   * Moves the pointer onto spot until the navigator page says it has come onto its field. A press is
   * then the field's: one that leaves the tab where it is says so of the browser, not of a click that
   * the frame never got.
   */
  async function pointAt(desk, [x, y]) {
    await until("the pointer on the frame's field", async () => {
      await desk.page.mouse.move(x + 1, y);
      await desk.page.mouse.move(x, y);
      return (await desk.notes("over")).length > 0;
    });
  }

  const changes = (requests) => requests.filter(({ method, path }) => method !== "GET" && !path.endsWith("/rpc")).map(({ method, path }) => `${method} ${path}`);

  // The sandbox of Chromium keeps a frame from the history of the tab; that of Firefox does not.
  if (kind === "chrome") {
    atDesk("a frame does not take the tab back", async (desk) => {
      const spot = await drawerThenAddon(desk, `user=${user.id}`);
      await pointAt(desk, spot);
      await desk.page.mouse.click(...spot);
      await desk.noted("asked");
      await sleep(SETTLED_MS);
      assert.equal((await desk.place()).screen, "addons/app/navigator");
      assert.ok(await desk.hasFrame());
    });
    return;
  }

  atDesk("the rest of a double click does nothing in the card a frame has gone back to", async (desk) => {
    const spot = await drawerThenAddon(desk, `user=${user.id}`);
    await pointAt(desk, spot);
    const requests = await requestsOf(async () => {
      await desk.page.mouse.click(...spot);
      await until("the card", () => desk.hasDialog()).catch(async (error) => {
        const asked = await desk.notes("asked").catch(() => []);
        throw new Error(`${error.message}: the page asked ${asked.length} times to go two back, at ${JSON.stringify(asked)} steps of the history`, { cause: error });
      });
      await desk.page.mouse.click(...spot);
      assert.equal(await desk.isPaused(), true);
      await sleep(PAUSE_OVER_MS);
      assert.equal((await desk.place()).search.get("user"), String(user.id), "the second click has closed the card");
    });
    assert.deepEqual(changes(requests), []);
    // The same click counts once the pause is over: the spot is no dead one.
    assert.notDeepEqual(changes(await requestsOf(() => desk.page.mouse.click(...spot))), []);
  });

  atDesk("nor in a card that is loaded anew: the addon's page was opened by itself", async (desk) => {
    const spot = await drawerThenAddon(desk, `user=${user.id}`);
    await desk.goto(`users?user=${user.id}`);
    await until("the card", () => desk.hasDialog());
    await desk.openAddon("navigator");
    const requests = await requestsOf(async () => {
      await desk.press("back");
      await until("the card", () => desk.hasDialog());
      assert.equal(await desk.isPaused(), true);
      await desk.page.mouse.click(...spot);
    });
    assert.deepEqual(changes(requests), []);
    assert.equal((await desk.place()).search.get("user"), String(user.id));
  });

  atDesk("what is typed for a frame does not go on in the form it has gone back to", async (desk) => {
    await drawerThenAddon(desk, "create=true");
    const requests = await requestsOf(async () => {
      await (await (await desk.frame()).$("#type")).focus();
      await desk.page.keyboard.type(WORD, { delay: 40 });
      await desk.page.keyboard.press("Enter");
      await until("the form", () => desk.hasDialog());
      await sleep(PAUSE_OVER_MS);
      await desk.page.keyboard.type(WORD);
      await desk.page.keyboard.press("Enter");
    });
    assert.deepEqual(changes(requests), []);
    assert.equal((await desk.place()).search.get("create"), "true");
    const typed = await desk.page.evaluate(() => [...document.querySelectorAll('[role="dialog"] input')].map((input) => input.value).join(" "));
    assert.doesNotMatch(typed, new RegExp(`[${WORD}]`));
  });

  atDesk("a screen that takes its time pauses the panel when it comes", async (desk) => {
    await desk.page.setCacheEnabled(false);
    await desk.goto("");
    const release = front.hold(/\/assets\/users-/);
    try {
      await desk.clickLink("/users");
      await until("the way to the clients", async () => (await desk.place()).screen === "users");
      await desk.openFromMenu("navigator");
      await desk.press("back");
      await until("the way back to the clients", async () => (await desk.place()).screen === "users");
      await sleep(PAUSE_OVER_MS);
      assert.equal(await desk.isPaused(), false);
    } finally {
      release();
    }
    const paused = await until("the clients", () => desk.page.evaluate(() => document.querySelector("main input[type=search]") && { inert: document.body.inert }));
    assert.deepEqual(paused, { inert: true });
    await until("the panel is free", async () => !(await desk.isPaused()));
  });
});
