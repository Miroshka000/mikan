# @getmikan/addon-ui

What a page of a [mikan](https://github.com/Miroshka000/mikan) addon (protocol v3) needs in the browser: the bridge to the panel, the colours of its theme, and a few components as CSS classes. It has no dependencies and works with any framework or none.

A page lives in a frame without a network, cookies or storage. All it gets, it asks of the panel through the bridge; every message, limit and refusal is in the [bridge reference](https://miroshka000.github.io/mikan/addons-v3/reference/bridge/).

## A page without a bundler

Copy `addon-ui.js` and `addon-ui.css` from the package's `dist` into the page's bundle. Inline scripts do not run there, so the page's own code is a file too.

```html
<!doctype html>
<meta charset="utf-8" />
<link rel="stylesheet" href="addon-ui.css" />
<div class="card" id="rules"></div>
<button class="btn primary" id="copy">Copy the list</button>
<script type="module" src="app.js"></script>
```

```js
// app.js
import { connect, PanelError } from "./addon-ui.js";

const panel = await connect();
const rules = await panel.call("rules.list", { page: 1 });
document.querySelector("#rules").textContent = rules.map((r) => r.name).join(", ");
panel.resize(document.body.offsetHeight);

document.querySelector("#copy").onclick = async () => {
  try {
    if (await panel.copy(rules.map((r) => r.name).join("\n"))) panel.toast("Copied");
  } catch (e) {
    if (e instanceof PanelError) panel.toast(e.code, "error");
  }
};
```

With a bundler, `npm install @getmikan/addon-ui`, then `import { connect } from "@getmikan/addon-ui"` and `import "@getmikan/addon-ui/addon-ui.css"`. The panel speaks to a page once, right after it has loaded, so the package must be in a script of `index.html`, not in one loaded later with `import()`.

## The panel

| | |
|---|---|
| `page`, `role`, `caps` | the id of the open page, who opened it (`owner` or `support`), the messages this panel takes |
| `lang`, `theme` | the panel's language and theme now; `on("lang", f)` and `on("theme", f)` tell of a change and give a function that stops that |
| `call(method, params, { deadlineMs })` | calls the addon (`ui.rpc`) and gives its result |
| `fetch(path, { method, body, deadlineMs })` | a request to the addon's HTTP routes: gives the JSON of an answer 2xx, not a `Response` |
| `confirm(text, { title, action, danger })` | a question in a dialog of the panel |
| `toast(text, kind)` | a line over the panel, `ok` or `error` |
| `resize(height)` | the height of the content |
| `navigate({ page })`, `navigate({ screen })` | another page of the addon or a screen of the panel |
| `copy(text)`, `download(name, content)`, `openExternal(url)` | what the admin agrees to in a dialog of the panel; a file is `.txt`, `.csv`, `.json` or `.png` |

- `confirm`, `navigate`, `copy`, `download` and `openExternal` give `false` when the admin said no.
- `navigate`, `copy`, `download` and `openExternal` work only right after a click: call them in its handler, before any `await`. Otherwise they are rejected with `no_gesture`.
- A failure is a `PanelError` with `code`, `status`, `retry` and `retryAfterS`. The addon's own error has no `status`; `0` means that the panel did not answer.
- Eight calls are on their way at once, the next ones wait their turn.

## The look

`connect()` puts the panel's language and colours on `<html>` and keeps them up to date. A colour is a CSS variable by its name in the reference: `surface_soft` is `--mikan-surface-soft`.

`addon-ui.css` has the classes `btn` (`primary`, `danger`, `ghost`), `input`, `select`, `switch` (a checkbox), `card`, `table`, `badge` (`ok`, `warn`, `danger`, `info`) and `empty`. Leave `body` without a background: the panel's own card shows through the frame.
