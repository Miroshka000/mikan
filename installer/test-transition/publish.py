#!/usr/bin/env python3
"""What the stand publishes, signed with keys made on the spot.

    publish.py keys STAND
        STAND/keys: a key of each kind an installer trusts, and the root and the certificate of www.py
    publish.py release STAND WWW VERSION FROM CHANNEL
        a release of mikan with the installer of STAND/installers/VERSION, in the index of releases
    publish.py catalog STAND WWW REF=VERSION...
        the catalog of addons v3 with these versions of these addons, in place of the one before

WWW is the directory www.py serves. The bytes are those the real commands publish: cmd/mikan-release here,
the catalog of getmikan/marketplace.
"""

import base64
import hashlib
import json
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
EXAMPLES = HERE.parents[1] / "testdata/addons-v3/catalog-dist"
OFFICIAL = HERE.parents[1] / "testdata/addons-v3/migrate/official-v2.json"

RELEASES = "github.com/Miroshka000/mikan/releases"
MARKETPLACE = "github.com/getmikan/marketplace/releases/latest/download"
IMAGE = "ghcr.io/miroshka000/mikan"
SIGNERS = ("release", "catalog", "timestamp", "registry", "getmikan")
HOSTS = ("github.com", "ghcr.io")
DAY = 24 * 60 * 60


def openssl(*args, data=None):
    return subprocess.run(["openssl", *map(str, args)], input=data, check=True, capture_output=True).stdout


def now(ahead=0):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + ahead))


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def digest_of(what):
    """The digest of an image nobody has: any will do, so long as it is always the same."""
    return "sha256:" + sha256(what.encode())


def b64(data):
    return base64.b64encode(data).decode()


def sign(keys, signer, data, context=""):
    # Ed25519 signs whole messages, which openssl reads from a file alone.
    with tempfile.TemporaryDirectory() as tmp:
        message = Path(tmp) / "message"
        message.write_bytes(context.encode() + data)
        return b64(openssl("pkeyutl", "-sign", "-rawin", "-inkey", keys / f"{signer}.pem", "-in", message))


def dump(doc):
    return (json.dumps(doc, ensure_ascii=False, indent=2) + "\n").encode()


def der(data, at=0):
    """The value of the DER element at a place, and where the next one is."""
    length, at = data[at + 1], at + 2
    if length & 0x80:
        size = length & 0x7F
        length, at = int.from_bytes(data[at : at + size], "big"), at + size
    return data[at : at + length], at + length


def anchor(certificate):
    """The subject and the public key of a certificate as webpki takes a root: without their outer tags."""
    fields, at = der(der(certificate)[0])[0], 0
    values = []
    while at < len(fields) and len(values) < 7:
        value, at = der(fields, at)
        values.append(value)
    _version, _serial, _algorithm, _issuer, _validity, subject, public_key = values
    return subject, public_key


def make_tls(keys):
    ec = ("-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes")
    openssl("req", "-x509", *ec, "-subj", "/CN=mikan stand root", "-days", "7", "-addext", "keyUsage=critical,keyCertSign",
            "-keyout", keys / "root.key", "-out", keys / "root.crt")
    openssl("req", "-new", *ec, "-subj", "/CN=mikan stand", "-keyout", keys / "tls.key", "-out", keys / "tls.csr")
    extensions = keys / "tls.ext"
    names = ",".join(f"DNS:{host}" for host in HOSTS)
    extensions.write_text(f"basicConstraints=critical,CA:FALSE\nextendedKeyUsage=serverAuth\nsubjectAltName={names}\n")
    openssl("x509", "-req", "-in", keys / "tls.csr", "-CA", keys / "root.crt", "-CAkey", keys / "root.key",
            "-CAcreateserial", "-days", "7", "-extfile", extensions, "-out", keys / "tls.crt")
    subject, public_key = anchor(openssl("x509", "-in", keys / "root.crt", "-outform", "DER"))
    (keys / "subject.der").write_bytes(subject)
    (keys / "spki.der").write_bytes(public_key)


def make_keys(stand):
    keys = stand / "keys"
    keys.mkdir(mode=0o700, parents=True)
    for signer in SIGNERS:
        openssl("genpkey", "-algorithm", "ed25519", "-out", keys / f"{signer}.pem")
        public = openssl("pkey", "-in", keys / f"{signer}.pem", "-pubout", "-outform", "DER")
        # Raw as release.rs has the keys of the releases, and as the documents of addons v3 write one.
        (keys / f"{signer}.pub").write_text(b64(public[-32:]) + "\n")
        (keys / f"{signer}.spki").write_text(f"ed25519:{b64(public)}\n")
    make_tls(keys)


def put(place, data):
    place.parent.mkdir(parents=True, exist_ok=True)
    place.write_bytes(data)


def put_signed(place, data, signature):
    put(place, data)
    put(place.with_name(place.name + ".sig"), (signature + "\n").encode())


def publish_release(stand, www, version, lowest, channel):
    keys, site = stand / "keys", www / RELEASES
    installer = (stand / "installers" / version / "mikan").read_bytes()
    here = f"download/v{version}"
    asset = {"url": f"https://{RELEASES}/{here}/mikan-x86_64", "sha256": sha256(installer)}
    manifest = dump({
        "version": version, "min_installer": version, "published": now(), "image": IMAGE, "digest": digest_of(version),
        "installer": {"x86_64": asset}, "notes": {"en": f"The notes of {version}"},
    })
    put(site / here / "mikan-x86_64", installer)
    places = [site / here / "manifest.json"]
    if channel == "stable":
        places.append(site / "latest/download/manifest.json")
    for place in places:
        put_signed(place, manifest, sign(keys, "release", manifest))
    place = site / "download/updates/index.json"
    releases = json.loads(place.read_bytes())["releases"] if place.exists() else []
    releases.insert(0, {"version": version, "channel": channel, "manifest": f"https://{RELEASES}/{here}/manifest.json", "from": lowest})
    index = dump({"schema": 1, "published": now(), "releases": releases})
    put_signed(place, index, sign(keys, "release", index))


def example(ref):
    """The manifest of an addon as the marketplace writes it: the bot's own, or that of a payment addon."""
    manifests = [json.loads(path.read_bytes()) for path in sorted(EXAMPLES.glob("manifest.*.json"))]
    like = "getmikan/telegram" if ref == "getmikan/telegram" else "getmikan/yookassa"
    return next(manifest for manifest in manifests if manifest["ref"] == like)


def publish_addon(keys, site, ref, version):
    """The files of one addon, and its entry in the root."""
    name = ref.removeprefix("getmikan/")
    images = {official["id"]: official["image"] for official in json.loads(OFFICIAL.read_bytes())["official"]}
    key = (keys / "getmikan.spki").read_text().strip()
    manifest = example(ref)
    manifest |= {"ref": ref, "version": version, "publisher": {"ns": "getmikan", "key": key}}
    manifest["runtime"] |= {"image": images[name], "digest": digest_of(f"{ref} {version}")}
    data = dump(manifest)
    signature = sign(keys, "getmikan", data, "mikan addon manifest v3\n")
    put_signed(site / f"manifest.{sha256(data)}.json", data, signature)
    build = {"version": version, "manifest_sha256": sha256(data), "manifest_sig": signature, "digest": manifest["runtime"]["digest"],
             "published_at": now(-60), "source": manifest["source"]}
    doc = dump({"format": 3, "ref": ref, "publisher": {"ns": "getmikan", "key": key}, "versions": [build]})
    file = f"addon.getmikan.{name}.json"
    put(site / file, doc)
    return {"ref": ref, "iid": name, "tier": "official", "doc": file, "doc_sha256": sha256(doc),
            "summary": {"name": manifest["name"], "description": manifest["description"], "version": version}}


def publish_catalog(stand, www, addons):
    keys, site = stand / "keys", www / MARKETPLACE
    before = site / "index.v3.json"
    # Above any CATALOG_SEQ_FLOOR of a build, and above the root of a moment ago.
    at = max(int(time.time()), json.loads(before.read_bytes())["seq"] + 1 if before.exists() else 0)
    index = dump({
        "format": 3, "seq": at, "expires": now(30 * DAY), "timestamp_keys": [(keys / "timestamp.spki").read_text().strip()],
        "addons": [publish_addon(keys, site, *addon.split("=")) for addon in sorted(addons)],
    })
    put_signed(site / "index.v3.json", index, sign(keys, "catalog", index, "mikan catalog index v3\n"))
    stamp = dump({"format": 3, "seq": at, "expires": now(3 * DAY), "index_seq": at, "index_sha256": sha256(index)})
    put_signed(site / "timestamp.v3.json", stamp, sign(keys, "timestamp", stamp, "mikan catalog timestamp v3\n"))


def main():
    command, stand, *rest = sys.argv[1:]
    if command == "keys":
        make_keys(Path(stand))
    elif command == "release":
        www, version, lowest, channel = rest
        publish_release(Path(stand), Path(www), version, lowest, channel)
    elif command == "catalog":
        publish_catalog(Path(stand), Path(rest[0]), rest[1:])
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
