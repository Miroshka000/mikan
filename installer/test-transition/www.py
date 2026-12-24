#!/usr/bin/env python3
"""GitHub, ghcr.io and whatever else the stand has files of, behind HTTPS_PROXY.

    www.py ROOT KEYS STATE

It takes CONNECT <host>:443, ends the TLS itself with the certificate of KEYS, and answers with the file
ROOT/<host>/<path>, 404 when there is none. A host ROOT has no directory of is refused, so nothing of a
scenario leaves the machine. STATE/www.port is written once it listens; every request goes to
STATE/www.log.
"""

import os
import ssl
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import unquote, urlsplit

ROOT, KEYS, STATE = (Path(arg).resolve() for arg in sys.argv[1:4])
TLS = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
TLS.load_cert_chain(KEYS / "tls.crt", KEYS / "tls.key")


def log(line):
    with open(STATE / "www.log", "a") as file:
        file.write(line + "\n")


class Proxy(BaseHTTPRequestHandler):
    # The side that asks may hold a connection open and never speak again.
    timeout = 60
    host = None

    def do_CONNECT(self):
        host, _, port = self.path.rpartition(":")
        if self.host or port != "443" or host.startswith(".") or "/" in host or not (ROOT / host).is_dir():
            log(f"CONNECT {self.path} 403")
            self.send_error(403)
            return
        self.wfile.write(b"HTTP/1.1 200 Connection established\r\n\r\n")
        self.connection = TLS.wrap_socket(self.connection, server_side=True)
        self.rfile = self.connection.makefile("rb")
        self.wfile = self.connection.makefile("wb")
        self.host = host
        # The request itself comes next, on the same connection.
        self.close_connection = False

    def do_GET(self):
        body = self.file()
        log(f"GET {self.host or ''}{self.path} {404 if body is None else 200}")
        if body is None:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def file(self):
        if self.host is None:
            return None
        site = ROOT / self.host
        path = (site / unquote(urlsplit(self.path).path).lstrip("/")).resolve()
        return path.read_bytes() if path.is_relative_to(site) and path.is_file() else None

    def finish(self):
        super().finish()
        # wrap_socket took the socket over from the server, which closes the one it knows.
        self.connection.close()

    def log_message(self, *_):
        pass


def main():
    server = ThreadingHTTPServer(("127.0.0.1", 0), Proxy)
    port = STATE / "www.port"
    port.with_suffix(".tmp").write_text(str(server.server_port))
    os.replace(port.with_suffix(".tmp"), port)
    server.serve_forever()


if __name__ == "__main__":
    main()
