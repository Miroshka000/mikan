"""Example bot holder for Mikan add-on API v3, Python 3.11+ with the standard library only.

    python bot.py            run inside the add-on container (or with `mikan addon credentials`)
    python bot.py --dry-run  print the request plan against a stand-in panel, no network
"""

import argparse
import logging
import signal
import sys
import threading

import config
import dry_run
from app import App
from problems import ApiError, FatalError, TransportError
from transport import HttpTransport

log = logging.getLogger("main")

STARTUP_RETRY_S = 5


def main() -> int:
    args = _parse_args()
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    if args.dry_run:
        return dry_run.run()
    return _run(config.load_config())


def _parse_args():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawTextHelpFormatter)
    parser.add_argument("--dry-run", action="store_true",
                        help="print the request plan against a stand-in panel and exit")
    return parser.parse_args()


def _run(cfg: config.Config) -> int:
    stopping = threading.Event()
    _stop_on_signals(stopping)
    app = App(HttpTransport(cfg.egress_proxy), cfg.api_base, cfg.bot_api_base,
              cfg.bootstrap, cfg.bot_token, stopping)
    failure: list[str] = []
    workers: list[threading.Thread] = []
    try:
        _start_session(app, stopping)
        app.prepare()
        workers += [_spawn(app.panel.run_refresher, stopping, failure),
                    _spawn(app.inbox.run, stopping, failure)]
        _guarded(app.updates.run, stopping, failure)
    except (FatalError, ApiError) as error:
        failure.append(str(error))
    stopping.set()
    for worker in workers:
        worker.join(timeout=30)
    if failure:
        # The host shows the exit reason to the admin; the add-on does not retry a refusal.
        log.error("stopped: %s", failure[0])
        return 1
    return 0


def _start_session(app: App, stopping: threading.Event) -> None:
    """Waits out a panel that is restarting; a refusal (FatalError) ends the process."""
    while not stopping.is_set():
        try:
            app.panel.handshake()
            return
        except TransportError as error:
            log.warning("panel not reachable yet: %s", error)
            stopping.wait(STARTUP_RETRY_S)


def _spawn(target, stopping, failure) -> threading.Thread:
    thread = threading.Thread(target=_guarded, args=(target, stopping, failure), daemon=True)
    thread.start()
    return thread


def _guarded(target, stopping: threading.Event, failure: list[str]) -> None:
    # A revoked grant or a stale epoch in any loop stops all of them.
    try:
        target()
    except FatalError as error:
        failure.append(str(error))
        stopping.set()


def _stop_on_signals(stopping: threading.Event) -> None:
    # The host stops the container with SIGTERM; finishing the current item keeps leases clean.
    for name in ("SIGTERM", "SIGINT"):
        if hasattr(signal, name):
            signal.signal(getattr(signal, name), lambda *_: stopping.set())


if __name__ == "__main__":
    sys.exit(main())
