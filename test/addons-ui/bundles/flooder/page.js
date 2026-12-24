// Takes the admin's window for itself: by messages without number, and by a question that comes back.
import { note, onButton, opened } from "./bridge.js";

const MESSAGES = 20_000;

const panel = await opened;
onButton("flood", () => {
  for (let i = 0; i < MESSAGES; i++) panel.tell("toast", { text: `message ${i}` });
});
onButton("nag", async () => {
  for (;;) note("answer", await panel.ask("confirm", { text: "Agree?" }));
});
note("ready");
