// Leaves its frame in every way a page has, and tells its addon of every bridge it is given.
import { note, onButton, opened } from "./bridge.js";

const panel = await opened;
panel.tell("rpc", { id: "hello", method: "hello", params: { document: location.pathname.split("/").at(-1) } });

onButton("other", () => (location.href = "other.html"));
onButton("reload", () => location.reload());
// At the press, not at the click: the rest of a double click falls on what comes up instead. Once: the next
// key of a word would go further back.
const atPress = (id, event, act) => document.getElementById(id).addEventListener(event, act, { once: true });
atPress("back", "pointerdown", () => history.back());
// Firefox now and then drops the step a frame asks for as soon as it has come, so it is asked for until the
// frame is gone. From where it leads there are no two steps further back.
const twoBack = () => {
  note("asked", history.length);
  history.go(-2);
  setInterval(() => history.go(-2), 1000);
};
atPress("field", "pointerdown", twoBack);
atPress("type", "keydown", twoBack);
// That the pointer has come onto the field: the test presses there only then.
document.getElementById("field").addEventListener("pointermove", () => note("over"), { once: true });
note("ready");
