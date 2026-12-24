import { connect } from "./addon-ui/index.js";

const log = document.getElementById("log");
const note = (what, value) => log.append(`${JSON.stringify([what, value])}\n`);

const panel = await connect();
const rows = await panel.call("rows");
document.getElementById("rows").textContent = rows.join(", ");
note("opened", { page: panel.page, role: panel.role, lang: panel.lang });
document.getElementById("confirm").addEventListener("click", async () => {
  note("confirmed", await panel.confirm("The rule goes for good.", { title: "Remove the rule?", action: "Remove", danger: true }));
});
