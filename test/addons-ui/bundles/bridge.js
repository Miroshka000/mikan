// The bridge as a page has it that speaks to it by itself. All that is said to the page stays in
// #log, a line of JSON each, for the test to read.
const log = document.getElementById("log");
export const note = (what, value) => log.append(`${JSON.stringify([what, value ?? null])}\n`);

let last = 0;
const waiting = new Map();

/** The panel's end of the bridge, once the panel has given it. */
export const opened = new Promise((resolve) => {
  addEventListener("message", ({ data, ports: [port] }) => {
    note("window", data);
    if (!port) return;
    port.onmessage = ({ data }) => {
      note("port", data);
      waiting.get(data.id)?.(data);
    };
    const tell = (type, fields) => port.postMessage({ type, ...fields });
    const ask = (type, fields) => new Promise((answered) => {
      waiting.set(++last, answered);
      tell(type, { id: last, ...fields });
    });
    resolve({ tell, ask });
  });
});

export const onButton = (id, act) => document.getElementById(id).addEventListener("click", act);
