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
atPress("field", "pointerdown", () => history.go(-2));
atPress("type", "keydown", () => history.go(-2));
note("ready");
