// The panel as the browsers of the test reach it: a proxy that writes down every request, whoever
// sent it, and can hold some back, as a slow line does.
import { once } from "node:events";
import { createServer, request } from "node:https";

export class Front {
  /** The requests in their order: {method, path, cookie, dest, site, status}; status is 0 before the answer. */
  journal = [];
  #held = [];
  #server;
  #panel;
  #ca;
  #name;

  /** tls has the key and the certificate for the browsers; ca is the panel's own certificate, and name what it is for. */
  constructor({ panel, name, ca, tls }) {
    this.#panel = new URL(panel);
    this.#ca = ca;
    this.#name = name;
    this.#server = createServer(tls, (incoming, outgoing) => void this.#pass(incoming, outgoing));
    this.#server.on("upgrade", (incoming, socket) => {
      this.#note(incoming);
      socket.destroy();
    });
  }

  /** Listens on a port of its own and gives the address of the admin panel there. */
  async open() {
    this.#server.listen(0, "127.0.0.1");
    await once(this.#server, "listening");
    return `https://127.0.0.1:${this.#server.address().port}${this.#panel.pathname}/`;
  }

  close() {
    this.#server.close();
    this.#server.closeAllConnections();
  }

  /** Holds back the requests whose path fits, until the function it gives is called. */
  hold(pattern) {
    const gate = Promise.withResolvers();
    const held = { pattern, opened: gate.promise };
    this.#held.push(held);
    return () => {
      this.#held = this.#held.filter((other) => other !== held);
      gate.resolve();
    };
  }

  #note({ method, url, headers }) {
    const entry = { method, path: url, cookie: "cookie" in headers, dest: headers["sec-fetch-dest"], site: headers["sec-fetch-site"], status: 0 };
    this.journal.push(entry);
    return entry;
  }

  async #pass(incoming, outgoing) {
    const entry = this.#note(incoming);
    await this.#held.find(({ pattern }) => pattern.test(incoming.url))?.opened;
    // The browser's own Host and Origin go on: the panel tells its own pages by them.
    const asked = request({ host: this.#panel.hostname, port: this.#panel.port, servername: this.#name, ca: this.#ca, method: incoming.method, path: incoming.url, headers: incoming.headers }, (answer) => {
      entry.status = answer.statusCode;
      outgoing.writeHead(answer.statusCode, answer.rawHeaders);
      answer.pipe(outgoing);
    });
    asked.on("error", () => outgoing.destroy());
    outgoing.on("close", () => asked.destroy());
    incoming.pipe(asked);
  }
}
