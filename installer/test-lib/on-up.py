#!/usr/bin/env python3
import hashlib, json, os, sys, time

iid, stand = sys.argv[1], os.environ["TEST_STATE"]


def refuse(why):
    with open(stand + "/unexpected", "a") as unexpected:
        unexpected.write(f"the container of {iid} is started, and {why}\n")
    sys.exit(why)


def installs(path):
    return json.load(open(path))["installs"].get(iid, {})


entry = installs("/opt/mikan/data/panel/addons/state.json")
service = json.load(open("/opt/mikan/addons/v3/compose.json"))["services"][iid]
if entry != installs("/opt/mikan/addons/state.json"):
    refuse("the two copies of the state are not one")
if str(entry.get("epoch")) != service["labels"]["mikan.epoch"]:
    refuse(f"the state has the epoch {entry.get('epoch')} and not that of the container")
files = {"bootstrap": "bootstrap_sha256", "bot_token": "bot_token_sha256"}
for name, sha256 in files.items():
    path = f"/run/mikan-addons/{iid}/{name}"
    token = open(path, "rb").read() if os.path.exists(path) else None
    if (token and hashlib.sha256(token).hexdigest()) != (entry.get(sha256) or None):
        refuse(f"its {name} is not the one of the state")
tables = {"inet mikan_addons", "bridge mikan_addons", "inet mikan_egress", "inet mikan_addons_stop"}
if missing := tables - set(os.listdir(stand + "/nft/tables")):
    refuse(f"there is no table {missing}")

# A scenario holds the start up for as long as hold-up is there.
if os.path.exists(stand + "/hold-up"):
    open(stand + "/held-up", "w").close()
    until = time.monotonic() + 60
    while os.path.exists(stand + "/hold-up") and time.monotonic() < until:
        time.sleep(0.05)

shake = {"format": 1, "at": int(time.time() * 1000), **{key: entry[key] for key in ("epoch", "digest", "manifest_sha256")}}
place = f"/opt/mikan/data/panel/addons/v3/handshakes/{iid}.json"
os.makedirs(os.path.dirname(place), exist_ok=True)
with open(place + ".tmp", "w") as file:
    json.dump(shake, file)
os.rename(place + ".tmp", place)
