import { connect, PanelError } from "./addon-ui.js";

const WORDS = {
  ru: { total: "Подписок", active: "Активных", online: "Сейчас в сети", refresh: "Обновить", failed: "Не удалось загрузить" },
  en: { total: "Subscriptions", active: "Active", online: "Online now", refresh: "Refresh", failed: "Could not load" },
};

const panel = await connect();
const rows = document.querySelector("#rows");
const refresh = document.querySelector("#refresh");
let overview = {};

function draw() {
  const words = WORDS[panel.lang] ?? WORDS.en;
  refresh.textContent = words.refresh;
  rows.replaceChildren(
    ...Object.entries(overview).map(([name, value]) => {
      const row = document.createElement("tr");
      for (const text of [words[name] ?? name, value]) row.insertCell().textContent = text;
      return row;
    }),
  );
  panel.resize(document.documentElement.offsetHeight);
}

async function load() {
  refresh.disabled = true;
  try {
    // A request to the addon's own code, which asks the panel.
    overview = await panel.fetch("/overview");
  } catch (err) {
    const words = WORDS[panel.lang] ?? WORDS.en;
    panel.toast(err instanceof PanelError ? `${words.failed}: ${err.code}` : words.failed, "error");
  } finally {
    refresh.disabled = false;
  }
  draw();
}

refresh.onclick = load;
panel.on("lang", draw);
await load();
