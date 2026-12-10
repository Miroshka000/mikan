#!/usr/bin/env python3
"""Real HTTP-01 ACME issuance and two-edge outage test. Requires Docker and OpenSSL."""
import argparse
import http.client
import json
import os
import re
from pathlib import Path
import socket
import ssl
import subprocess
import tempfile
import time
import uuid

PEBBLE = "ghcr.io/letsencrypt/pebble@sha256:0c81f05db371f436c97fb894bd6d2ab8fc9c8e2ce40f8bef8a8e15941bcd75ef"
PYTHON = "python@sha256:9ef1a599f863231c3d91e941389bfdc4a2d6070557243d54df1a4e57015b960e"
TOKEN = "abcdefghijklmnopqrstuvwx"
# The key the relays sign in to the panel with; panel.py takes this one only.
RELAY_KEY = "ci-subscription-token"
# The relay as the installer runs it (installer/src/sub.rs, relay_args): the release image's
# user, which owns the relay's key and certificates, and where the key file is mounted.
RELAY_UID = "65532"
KEY_DIR, KEY_FILE = "/run/secrets", "mikan_sub_token"


def tls_handshake(number, context, name="sub.test", timeout=8):
    with socket.create_connection(("127.0.0.1", number), timeout=timeout) as raw:
        with context.wrap_socket(raw, server_hostname=name):
            pass


def failed_http_challenge(log):
    # This control uses a fresh CA and one requesting edge. TLS-ALPN fails first;
    # require the HTTP attempt and its subsequent INVALID completion, not just any error.
    attempt = re.search(r"Attempting to validate w/ HTTP: http://sub\.test:81/\.well-known/acme-challenge/\S+", log)
    return bool(attempt and re.search(r"authz \S+ set INVALID by completed challenge", log[attempt.end():]))


def require_issuance_failure(probe, *, listener_ready, challenge_failed, seconds=12):
    """A dead listener or absent validation attempt must never pass this control."""
    listener_ready()
    deadline = time.monotonic() + seconds
    failures = 0
    while time.monotonic() < deadline:
        try:
            probe()
        except ssl.SSLError:
            failures += 1
        except OSError as error:
            raise AssertionError("edge listener unavailable during ACME control") from error
        else:
            raise AssertionError("certificate issued despite broken HTTP-01 and TLS-ALPN")
        listener_ready()
        time.sleep(0.2)
    assert failures and challenge_failed(), "no failed HTTP-01 challenge was observed"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--image", default="mikan:ci", help="the panel's release image, which the installer runs the relay from (mikan sub)")
    parser.add_argument("--break-http-01", action="store_true", help="negative control: certificate issuance must fail with HTTP-01 unreachable")
    args = parser.parse_args()
    prefix = "mikan-sub-test-" + uuid.uuid4().hex[:10]
    network = prefix + "-net"
    containers, volumes = [], []

    def docker(*args, **kwargs):
        return subprocess.check_output(["docker", *args], text=True, **kwargs).strip()

    def create(name, *arguments):
        containers.append(name)
        local_hosts = os.environ.get("NO_PROXY", "") + "," + os.environ.get("no_proxy", "") + ",pebble,panel.test,sub.test,127.0.0.1,localhost"
        docker("create", "--name", name, "-e", "NO_PROXY=" + local_hosts, "-e", "no_proxy=" + local_hosts, *arguments)

    def copy_fixture(name, source, target):
        docker("cp", str(source), name + ":" + target)

    def as_root(volume, at, script, **kwargs):
        # What the installer does on the host as root, done in the volume the relay mounts.
        docker("run", "--rm", "-i", "--user", "0", "-v", volume + ":" + at, "--entrypoint", "sh", args.image, "-c", script, **kwargs)

    def port(name, number):
        return int(docker("port", name, str(number)).rsplit(":", 1)[1])

    def fetch(number, context, path="/sub/" + TOKEN, name="sub.test", timeout=8):
        connection = http.client.HTTPConnection("127.0.0.1", number, timeout=timeout)
        raw = socket.create_connection(("127.0.0.1", number), timeout=timeout)
        connection.sock = context.wrap_socket(raw, server_hostname=name)
        try:
            connection.request("GET", path, headers={"Host": name, "User-Agent": "mihomo/ci", "X-Hwid": "ci-device", "Cookie": "must-not-reach-origin=1"})
            response = connection.getresponse()
            return response.status, dict(response.getheaders()), response.read()
        finally:
            connection.close()

    def until(action, seconds=90):
        deadline, last = time.monotonic() + seconds, None
        while time.monotonic() < deadline:
            try:
                return action()
            except (OSError, http.client.HTTPException, AssertionError) as error:
                last = error
                time.sleep(0.2)
        raise AssertionError("integration deadline exceeded") from last

    docker("network", "create", network)
    try:
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            cert, key = directory / "test-ca.pem", directory / "test-key.pem"
            subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key), "-out", str(cert), "-days", "1", "-subj", "/CN=mikan-sub-ci", "-addext", "subjectAltName=DNS:pebble,DNS:panel.test,IP:127.0.0.1", "-addext", "basicConstraints=critical,CA:TRUE"], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            # These are ephemeral test keys, used only inside this test network.
            cert.chmod(0o644)
            key.chmod(0o644)
            config = directory / "pebble.json"
            config.write_text(json.dumps({"pebble": {"listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000", "certificate": "/tmp/test-ca.pem", "privateKey": "/tmp/test-key.pem", "httpPort": 81 if args.break_http_01 else 80, "tlsPort": 4443}}))
            config.chmod(0o644)
            ca = prefix + "-ca"
            create(ca, "--network", network, "--network-alias", "pebble", "-p", "127.0.0.1::15000", "-e", "PEBBLE_VA_NOSLEEP=1", "-e", "PEBBLE_WFE_NONCEREJECT=0", "-e", "PEBBLE_AUTHZREUSE=0", PEBBLE, "-config", "/tmp/pebble.json")
            docker("cp", str(directory), ca + ":/tmp")
            docker("start", ca)
            trust = ssl.create_default_context(cafile=str(cert))
            trust.minimum_version = ssl.TLSVersion.TLSv1_2
            management = port(ca, 15000)
            def root_certificate():
                connection = http.client.HTTPSConnection("127.0.0.1", management, context=trust, timeout=5)
                try:
                    connection.request("GET", "/roots/0")
                    response = connection.getresponse()
                    assert response.status == 200
                    return response.read().decode()
                finally:
                    connection.close()
            root = until(root_certificate)
            issued_trust = ssl.create_default_context(cadata=root)
            issued_trust.minimum_version = ssl.TLSVersion.TLSv1_2
            trust_volume = prefix + "-trust"
            volumes.append(trust_volume)
            origin = prefix + "-origin"
            create(origin, "--network", network, "--network-alias", "panel.test", "-v", trust_volume + ":/trust", PYTHON, "python", "/tmp/panel.py")
            for fixture in (cert, key):
                copy_fixture(origin, fixture, "/tmp/" + fixture.name)
            copy_fixture(origin, Path(__file__).with_name("panel.py"), "/tmp/panel.py")
            docker("start", origin)
            copy_fixture(origin, cert, "/trust/test-ca.pem")
            # The relays run as the installer starts them: from the release image with the relay
            # as entrypoint, no capabilities (a namespaced sysctl opens the low ports), the key a
            # read-only file of the relay's user, the certificates on a volume that user owns.
            # Only the trust in the test CA, the CA and the circuit's timings are the test's.
            secret = prefix + "-key"
            volumes.append(secret)
            as_root(secret, "/s", "cat > /s/{f} && chown {u}:{u} /s/{f} && chmod 0400 /s/{f}".format(f=KEY_FILE, u=RELAY_UID), input=RELAY_KEY + "\n")
            edges = []
            for index in range(1 if args.break_http_01 else 2):
                name, volume = prefix + "-edge-" + str(index), prefix + "-acme-" + str(index)
                volumes.append(volume)
                as_root(volume, "/a", "chown {u}:{u} /a && chmod 0700 /a".format(u=RELAY_UID))
                options = ["--network", network]
                if index == 0:
                    options += ["--network-alias", "sub.test"]
                create(name, *options,
                       "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--pids-limit", "64", "--memory", "512m",
                       "--sysctl", "net.ipv4.ip_unprivileged_port_start=0", "-p", "127.0.0.1::443",
                       "-v", volume + ":/data/acme", "-v", secret + ":" + KEY_DIR + ":ro", "-e", "MIKAN_SUB_TOKEN_FILE=" + KEY_DIR + "/" + KEY_FILE,
                       "-v", trust_volume + ":/test-ca:ro", "-e", "SSL_CERT_FILE=/test-ca/test-ca.pem",
                       "--entrypoint", "/usr/local/bin/mikan-sub", args.image,
                       "-domain", "sub.test", "-email", "ci@example.com", "-upstream", "https://panel.test:8443", "-path", "sub", "-data", "/data/acme",
                       "-acme-directory", "https://pebble:14000/dir", "-failure-threshold", "1", "-retry-delay", "30s", "-metrics-listen", "127.0.0.1:9091")
                docker("start", name)
                edges.append((name, port(name, 443)))
            for name, _ in edges:
                assert RELAY_KEY not in docker("inspect", name), "docker inspect shows the relay's key"
            def profile(number):
                status, headers, body = fetch(number, issued_trust)
                assert status == 200 and body == b"proxies: []\n", (status, body)
                assert not any(name.startswith("X-Mikan-Relay-") for name in headers), "private authentication metadata leaked"
                return headers
            if args.break_http_01:
                def listener_ready():
                    assert docker("inspect", "--format", "{{.State.Running}}", edges[0][0]) == "true", "edge exited"
                    with socket.create_connection(("127.0.0.1", edges[0][1]), timeout=3):
                        pass
                until(listener_ready)
                require_issuance_failure(
                    lambda: tls_handshake(edges[0][1], issued_trust),
                    listener_ready=listener_ready,
                    challenge_failed=lambda: failed_http_challenge(docker("logs", ca, stderr=subprocess.STDOUT)),
                )
                print("PASS: broken HTTP-01 cannot issue a certificate (TLS-ALPN is also unreachable)", flush=True)
                return
            # Pebble uses an unreachable TLS-ALPN port (4443), forcing HTTP-01.
            # HTTP-01 must reach the instance currently issuing its own certificate.
            until(lambda: profile(edges[0][1]))
            print("PASS: first HTTP-01 certificate and trusted HTTPS", flush=True)
            docker("network", "disconnect", network, edges[0][0])
            docker("network", "connect", network, edges[0][0])
            docker("network", "disconnect", network, edges[1][0])
            docker("network", "connect", "--alias", "sub.test", network, edges[1][0])
            edges = [(name, port(name, 443)) for name, _ in edges]
            until(lambda: profile(edges[1][1]))
            print("PASS: second independent HTTP-01 certificate", flush=True)
            # Persisted certificate remains usable across restart, without reissuing it.
            docker("restart", edges[0][0])
            edges[0] = (edges[0][0], port(edges[0][0], 443))
            until(lambda: profile(edges[0][1]))
            for _, number in edges:
                status, _, _ = fetch(number, issued_trust, "/metrics")
                assert status == 404, "metrics leaked onto the public listener"
            docker("stop", origin)
            for name, number in edges:
                for _ in range(3):
                    assert profile(number).get("X-Mikan-Offline") == "true"
                metrics = docker("exec", name, "wget", "-Y", "off", "-qO-", "http://127.0.0.1:9091/metrics")
                assert "mikan_sub_circuit_skipped_total 2" in metrics
                assert RELAY_KEY not in metrics and TOKEN not in metrics and "ci-device" not in metrics
            docker("start", origin)
            time.sleep(30.1)
            for _, number in edges:
                def online(number=number):
                    headers = profile(number)
                    assert "X-Mikan-Offline" not in headers
                    return headers
                until(online)
            print("PASS: two HTTP-01 issuances, trusted TLS, certificate restart, two-edge outage/recovery, private metrics")
            # A second saved subscription must also disappear when the edge key is revoked.
            other_path = "/sub/" + TOKEN[::-1]
            for _, number in edges:
                assert fetch(number, issued_trust, other_path)[0] == 200
            docker("exec", origin, "touch", "/tmp/revoked")
            for _, number in edges:
                status, headers, _ = fetch(number, issued_trust)
                assert status == 404 and "X-Mikan-Relay-Authenticated" not in headers
            docker("stop", origin)
            for _, number in edges:
                status, headers, _ = fetch(number, issued_trust, other_path)
                assert status == 502 and "X-Mikan-Offline" not in headers, "revoked key retained another subscription"
            print("PASS: private key verification clears all offline profiles on both edges")
    except BaseException:
        for name in containers:
            subprocess.run(["docker", "logs", "--tail", "50", name], check=False)
        raise
    finally:
        for name in reversed(containers):
            subprocess.run(["docker", "rm", "-f", name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for volume in volumes:
            subprocess.run(["docker", "volume", "rm", volume], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        subprocess.run(["docker", "network", "rm", network], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


if __name__ == "__main__":
    main()
