#!/usr/bin/env python3
"""The panel of v3 for as long as its container runs (docker.sh): it carries out the plan of the move and
answers with want.json and the mark, as internal/panel/addons/v3migrate has them. An addon shakes hands
when Docker starts it (test-lib/on-up.py).

A scenario may put into TEST_STATE/panel:

    hold       the panel does nothing while it is there
    refuse     a code: the plan is refused whole
    outcomes   how the move of an addon ends, one on a line: <iid> <outcome> [<code>]; the rest are moved
"""

import json
import os
import shutil
import sys
import time
from pathlib import Path

STATE = Path(os.environ["TEST_STATE"])
ADDONS = Path("/opt/mikan/data/panel/addons")
V3 = ADDONS / "v3"
STANDS = {"moved", "pending_consent", "stopped", "failed"}


def runs():
    services = STATE / "docker/services/panel"
    return text(services) == "running" and text(STATE / "docker/panel-run") == sys.argv[1]


def text(path):
    try:
        return path.read_text().strip()
    except FileNotFoundError:
        return ""


def read(path):
    """The document there, {} when there is none: the host replaces its files whole."""
    return json.loads(text(path) or "{}")


def write(path, doc):
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(json.dumps(doc))
    os.replace(tmp, path)


def now():
    return time.time_ns() // 1_000_000


def outcomes():
    said = {}
    for line in text(STATE / "panel/outcomes").splitlines():
        iid, outcome, *code = line.split()
        if outcome not in STANDS:
            sys.exit(f"no outcome {outcome}")
        said[iid] = {"outcome": outcome, **({"code": code[0]} if code else {})}
    return said


def keep(kind, sha256):
    """Puts a document of the plan where want.json is read with it."""
    place = V3 / kind / sha256
    place.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(V3 / "plan" / sha256, place)


def wanted(plan, item):
    docs = plan["docs"]
    named = [
        {"doc": f"catalog_{name}", "sha256": docs[name], "sig": text(V3 / "plan" / docs[f"{name}_sig"])}
        for name in ("index", "timestamp")
    ]
    named.append({"doc": "addon_doc", "sha256": item["doc_sha256"]})
    if publisher := item.get("publisher_doc_sha256"):
        named.append({"doc": "publisher_doc", "sha256": publisher})
    for doc in named:
        keep("docs", doc["sha256"])
    keep("manifests", item["manifest_sha256"])
    return {
        "ref": item["ref"], "version": item["version"], "tier": "official", "source_kind": "catalog", "digest": item["digest"],
        "manifest_sha256": item["manifest_sha256"], "rev": 1, "holder": item["iid"] == "telegram" and plan["holder"] != "none",
        "run": True, "docs": named,
    }


def move(plan):
    said = outcomes()
    installs = {stop["iid"]: {"outcome": "stopped"} for stop in plan["stop"]}
    want = read(V3 / "want.json") or {"format": 1, "installs": {}}
    for item in plan["adopt"] + plan["install"]:
        installs[item["iid"]] = outcome = said.get(item["iid"], {"outcome": "moved"})
        if outcome["outcome"] == "moved":
            want["installs"][item["iid"]] = wanted(plan, item)
    want["gen"] = now()
    write(V3 / "want.json", want)
    mark = {"format": 1, "state": "done", "plan_id": plan["id"], "at": now(), "want_gen": want["gen"], "installs": installs}
    write(V3 / "status.json", mark)
    # Done with it, the panel deletes its copy: the plan last, so that a cut leaves nothing half read.
    (V3 / "plan.json").unlink()
    shutil.rmtree(V3 / "plan", ignore_errors=True)


def left_behind():
    """Whether an addon of protocol 1 or 2 is there that no plan has said anything of."""
    adapters = read(ADDONS / "state.json").get("adapters") or {}
    return any(entry.get("status") != "stopped" for entry in adapters.values())


def turn():
    if (STATE / "panel/hold").exists():
        return
    plan, mark = read(V3 / "plan.json"), read(V3 / "status.json")
    if plan and (code := text(STATE / "panel/refuse")):
        if mark.get("plan_id") != plan["id"]:
            write(V3 / "status.json", {"format": 1, "state": "need_plan", "plan_id": plan["id"], "at": now(), "code": code})
    elif plan:
        move(plan)
    elif not mark and left_behind():
        write(V3 / "status.json", {"format": 1, "state": "need_plan", "at": now()})


while runs():
    turn()
    time.sleep(0.05)
