#!/usr/bin/env python3
"""Opt-in disposable loopback snapshot matrix. No production endpoints/credentials."""

import argparse
import base64
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

HERE = Path(__file__).resolve().parent
DOCKER = ["docker", "-H", "unix:///var/run/docker.sock"]
VERSIONS = ("v2.5.2", "v3.2.0")
POLICIES = ("v1", "v2-enabled", "v2-disabled")
OLD = b"Value: fixture-old\n"
HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def cmd(args, *, env=None, timeout=60, check=True, umask=-1):
    try:
        run = subprocess.run(args, env=env, timeout=timeout, umask=umask,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    except subprocess.TimeoutExpired:
        # Keep the timeout classification usable by probe(), but never
        # include a subprocess's full argv or captured output in a traceback.
        raise subprocess.TimeoutExpired(args[0], timeout) from None
    if check and run.returncode:
        raise RuntimeError(f"{args[0]} command failed (exit {run.returncode}); raw output suppressed")
    return run.stdout, run.returncode


def assert_free():
    probes = []
    try:
        for port in (8848, 9848):
            sock = socket.socket()
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            probes.append(sock)
            sock.bind(("127.0.0.1", port))
    finally:
        for sock in probes:
            sock.close()


def post(path, values):
    data = urllib.parse.urlencode(values).encode()
    with HTTP.open(urllib.request.Request("http://127.0.0.1:8848" + path, data=data), timeout=2) as response:
        return response.status


def start(version, name, password):
    image = "nacos/nacos-server:" + version
    cmd([*DOCKER, "image", "inspect", image])  # no external pull
    assert_free()
    config = {
        "MODE": "standalone", "NACOS_AUTH_ENABLE": "true",
        "NACOS_AUTH_ADMIN_ENABLE": "true", "NACOS_AUTH_CONSOLE_ENABLE": "true",
        "NACOS_AUTH_TOKEN": base64.b64encode(secrets.token_bytes(48)).decode(),
        "NACOS_AUTH_IDENTITY_KEY": "fixture", "NACOS_AUTH_IDENTITY_VALUE": secrets.token_hex(16),
        "JVM_XMS": "256m", "JVM_XMX": "512m", "JVM_XMN": "128m",
    }
    cmd([*DOCKER, "run", "--pull", "never", "--rm", "-d", "--name", name,
         "-p", "127.0.0.1:8848:8848", "-p", "127.0.0.1:9848:9848",
         *[item for k in config for item in ("-e", k)],
         image], env={**os.environ, **config})
    # Bootstrap only our disposable server. Endpoints differ by server generation.
    endpoint = "/nacos/v1/auth/users/admin" if version.startswith("v2") else "/nacos/v3/auth/user/admin"
    for _ in range(120):
        try:
            if post(endpoint, {"password": password}) == 200:
                return
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(1)
    raise RuntimeError("disposable Nacos bootstrap timed out")


def probe(bins, policy, directory, data_id, op, password, username="nacos"):
    directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    env = {**os.environ, "SNAPSHOT_FIXTURE": "1", "SNAPSHOT_PASSWORD": password,
           "SNAPSHOT_DISABLED": "1" if policy == "v2-disabled" else "0",
           "SNAPSHOT_USERNAME": username}
    try:
        output, _ = cmd([str(bins["v1" if policy == "v1" else "v2"]), str(directory), data_id, op],
                        env=env, timeout=40, umask=0o022)
    except subprocess.TimeoutExpired:
        return "timeout"
    lines = [line.removeprefix("PROBE_RESULT ") for line in output.splitlines()
             if line.startswith("PROBE_RESULT ")]
    if len(lines) != 1:
        raise RuntimeError("probe did not return a unique structured result")
    return json.loads(lines[0])["result"]


def cached_files(directory):
    # Only synthetic test payloads, never production cache paths.
    return [p for p in (directory / "cache").rglob("*")
            if p.is_file() and p.read_bytes() == OLD]


def fixture_snapshot(directory, data_id):
    # v1/v2 both use dataId@@group@@tenant under cache/config.
    # A fixture is explicitly synthetic when legacy read is unsupported.
    path = directory / "cache" / "config" / (data_id + "@@SNAPSHOT_FIXTURE@@")
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    path.write_bytes(OLD)
    path.chmod(0o600)
    stamp = time.time() - 48 * 3600
    os.utime(path, (stamp, stamp))


def legacy_login_status(password):
    # Only status, never the returned token. Old SDK uses this exact path.
    for _ in range(3):
        try:
            return post("/nacos/v1/auth/users/login", {"username": "nacos", "password": password})
        except urllib.error.HTTPError as err:
            return err.code
        except OSError:
            time.sleep(1)
    return None


def legacy_config_status(password):
    # Probe the old transport independently. Tokens and responses stay private.
    url = "http://127.0.0.1:8848/nacos/v1/auth/users/login"
    try:
        with HTTP.open(urllib.request.Request(url, data=urllib.parse.urlencode(
                {"username": "nacos", "password": password}).encode()), timeout=2) as response:
            token = json.load(response).get("accessToken")
        query = urllib.parse.urlencode({"accessToken": token, "dataId": "snapshot-network",
                                       "group": "SNAPSHOT_FIXTURE"})
        with HTTP.open("http://127.0.0.1:8848/nacos/v1/cs/configs?" + query, timeout=2) as response:
            return response.status
    except urllib.error.HTTPError as err:
        return err.code
    except (OSError, ValueError):
        return None


def login_token(version, username, password):
    endpoint = "/nacos/v1/auth/users/login" if version.startswith("v2") else "/nacos/v3/auth/user/login"
    request = urllib.request.Request("http://127.0.0.1:8848" + endpoint,
                                     data=urllib.parse.urlencode({"username": username, "password": password}).encode())
    with HTTP.open(request, timeout=5) as response:
        doc=json.load(response)
    token = doc.get("accessToken")
    if not token:
        raise RuntimeError("fixture authentication returned no token")
    return token


def create_denied_user(version, password, denied_password):
    token = login_token(version, "nacos", password)
    endpoint = "/nacos/v1/auth/users" if version.startswith("v2") else "/nacos/v3/auth/user"
    result = post(endpoint, {"username": "fixture_reader", "password": denied_password, "accessToken": token})
    if result != 200:
        raise RuntimeError("fixture account creation failed")
    # Demonstrate that the identity exists and logs in, without granting any
    # role or resource permission.
    login_token(version, "fixture_reader", denied_password)


def matrix(version, bins, root, app_root=None):
    name = "fresh112-snapshot-" + uuid.uuid4().hex[:12]
    password = "Fixture!" + secrets.token_urlsafe(24)
    denied = "Wrong!" + secrets.token_urlsafe(24)
    records = {}
    try:
        start(version, name, password)
        create_denied_user(version, password, denied)
        records["unprivileged_identity_login"] = "ok"
        # Server may accept bootstrap before gRPC is ready. Publication is the
        # authenticated readiness gate for the exact test data.
        for data_id in ("snapshot-network", "snapshot-auth", "snapshot-delete", "snapshot-rbac"):
            for attempt in range(10):
                if probe(bins, "v2-disabled", root / "publisher", data_id, "publish", password) == "ok":
                    break
                time.sleep(2)
            else:
                raise RuntimeError("authenticated fixture publication failed")
        records["legacy_login_http"] = legacy_login_status(password)
        records["legacy_config_http"] = legacy_config_status(password)
        if app_root:
            env = {**os.environ, "NACOS_INTEGRATION_TEST": "1",
                   "NACOS_TEST_USERNAME": "nacos", "NACOS_TEST_PASSWORD": password}
            cmd(["go", "-C", str(app_root), "test", "./common/nacos", "-run", "^TestNacosIntegration", "-count=1"],
                env=env, timeout=180)
            records["application_integration"] = "passed"
        for policy in POLICIES:
            r = records[policy] = {}
            for case in ("network", "auth", "delete", "rbac"):
                directory = root / policy / case
                r[f"{case}_seed"] = probe(bins, policy, directory, f"snapshot-{case}", "get", password)
                if policy == "v1" and r[f"{case}_seed"] != "old":
                    fixture_snapshot(directory, f"snapshot-{case}")
                    r[f"{case}_synthetic_seed"] = True
                if r[f"{case}_seed"] == "old":
                    snapshots = cached_files(directory)
                    if not snapshots:
                        raise RuntimeError("successful fixture read produced no expected snapshot")
                    if case == "network":
                        r["snapshot_file_mode"] = oct(snapshots[0].stat().st_mode & 0o777)
                        old_time = time.time() - 48 * 3600
                        for path in snapshots:
                            os.utime(path, (old_time, old_time))
            r["wrong_password_cold"] = probe(bins, policy, root / policy / "auth-cold",
                                              "snapshot-auth", "get", denied)
            r["wrong_password_warm"] = probe(bins, policy, root / policy / "auth",
                                              "snapshot-auth", "get", denied)
            r["denied_identity_cold"] = probe(bins, policy, root / policy / "rbac-cold",
                                             "snapshot-rbac", "get", denied, "fixture_reader")
            r["denied_identity_warm"] = probe(bins, policy, root / policy / "rbac",
                                             "snapshot-rbac", "get", denied, "fixture_reader")
            r["missing_cold"] = probe(bins, policy, root / policy / "missing",
                                        "never-published", "get", password)
        disabled = records["v2-disabled"]
        failover = root / "v2-disabled" / "failover"
        disabled["local_failover_override"] = probe(
            bins, "v2-disabled", failover, "snapshot-network", "failover", password)
        disabled["private_ignores_old_failover"] = probe(
            bins, "v2-disabled", failover, "snapshot-network", "private_get", password)
        disabled["private_wrong_auth"] = probe(
            bins, "v2-disabled", failover, "snapshot-network", "private_get", denied)
        write_error = root / "v2-disabled" / "write-error"
        disabled["write_error_get"] = probe(
            bins, "v2-disabled", write_error, "snapshot-network", "write_error", password)
        disabled["write_error_log_has_fixture_payload"] = any(
            b"fixture-old" in p.read_bytes() for p in (write_error / "log").rglob("*") if p.is_file())
        if probe(bins, "v2-disabled", root / "publisher", "snapshot-delete", "delete", password) != "ok":
            raise RuntimeError("fixture delete failed")
        # Wait for authenticated v2 query to observe deletion, not a cache.
        for _ in range(20):
            if probe(bins, "v2-disabled", root / "delete-check", "snapshot-delete", "get", password) == "empty":
                break
            time.sleep(1)
        else:
            raise RuntimeError("fixture deletion not observed")
        for policy in POLICIES:
            r = records[policy]
            directory = root / policy / "delete"
            r["deleted_warm"] = probe(bins, policy, directory, "snapshot-delete", "get", password)
            r["old_snapshot_after_delete"] = bool(cached_files(directory))
        # Only stop our uniquely named disposable container. Every subsequent
        # query is a fresh process with either cold or 48-hour-old cache.
        cmd([*DOCKER, "stop", name], timeout=30)
        for _ in range(20):
            try:
                assert_free()
                break
            except OSError:
                time.sleep(1)
        else:
            raise RuntimeError("disposable ports did not release")
        for policy in POLICIES:
            r = records[policy]
            r["network_cold"] = probe(bins, policy, root / policy / "network-cold",
                                      "snapshot-network", "get", password)
            r["network_warm_48h"] = probe(bins, policy, root / policy / "network",
                                         "snapshot-network", "get", password)
            r["network_after_delete"] = probe(bins, policy, root / policy / "delete",
                                               "snapshot-delete", "get", password)
        records["v2-disabled"]["private_network_failure"] = probe(
            bins, "v2-disabled", root / "v2-disabled" / "failover",
            "snapshot-network", "private_get", password)
        assert_expected(version, records)
        return records
    finally:
        # No global removal/prune and no shared Docker names.
        cmd([*DOCKER, "rm", "-f", name], timeout=30, check=False)


def assert_expected(version, records):
    # These exact pinned v2 behaviors are policy regressions. Keep v1 legacy
    # compatibility observations explicit instead of claiming that a failed
    # live seed constitutes a successful server read.
    legacy = records["v1"]
    enabled = records["v2-enabled"]
    disabled = records["v2-disabled"]
    if records["legacy_login_http"] != 200:
        raise RuntimeError("legacy login API status changed or transport unavailable")
    if records["unprivileged_identity_login"] != "ok":
        raise RuntimeError("unprivileged fixture identity could not authenticate")
    if version == "v2.5.2":
        if legacy.get("snapshot_file_mode") != "0o644":
            raise RuntimeError("v1 snapshot file mode changed under fixture umask 022")
        if records["legacy_config_http"] != 200 or any(legacy[case + "_seed"] != "old" for case in
                                                      ("network", "auth", "delete", "rbac")):
            raise RuntimeError("v1 authenticated seed failed against Nacos 2.5.2")
        if any(legacy[k] != "forbidden" for k in
               ("wrong_password_cold", "wrong_password_warm", "denied_identity_cold", "denied_identity_warm")):
            raise RuntimeError("v1 HTTP 403 behavior changed")
    elif version == "v3.2.0":
        if records["legacy_config_http"] != 404 or any(legacy[case + "_seed"] != "empty" for case in
                                                      ("network", "auth", "delete", "rbac")):
            raise RuntimeError("legacy v1 transport behavior changed on Nacos 3.2.0")
        if not legacy.get("network_synthetic_seed"):
            raise RuntimeError("expected explicit synthetic warm seed on unsupported legacy API")
    if (legacy["network_cold"] != "remote_cache_error" or legacy["network_warm_48h"] != "old"
            or legacy["deleted_warm"] != "empty" or legacy["old_snapshot_after_delete"]
            or legacy["network_after_delete"] == "old"):
        raise RuntimeError("v1 snapshot network/deletion behavior changed")
    for r in (enabled, disabled):
        if r.get("snapshot_file_mode") != "0o644":
            raise RuntimeError("v2 snapshot file mode changed under fixture umask 022")
        for case in ("network", "auth", "delete", "rbac"):
            if r[case + "_seed"] != "old":
                raise RuntimeError("v2 authenticated seed failed")
        if r["missing_cold"] != "empty" or r["deleted_warm"] != "empty" or r["old_snapshot_after_delete"]:
            raise RuntimeError("v2 missing/deleted config regression")
    if any(enabled[key] != "old" for key in
           ("wrong_password_warm", "denied_identity_warm", "network_warm_48h")):
        raise RuntimeError("v2 enabled stale fallback changed; reevaluate policy")
    if any(enabled[key] not in ("error", "init_error") for key in
           ("wrong_password_cold", "denied_identity_cold", "network_cold")) or enabled["network_after_delete"] == "old":
        raise RuntimeError("v2 enabled cold/deleted behavior changed")
    if any(disabled[key] not in ("error", "init_error") for key in
           ("wrong_password_warm", "wrong_password_cold", "network_cold", "network_warm_48h",
            "private_wrong_auth", "private_network_failure",
            "denied_identity_cold", "denied_identity_warm", "network_after_delete")):
        raise RuntimeError("v2 disabled accepted invalid configuration")
    if disabled["local_failover_override"] != "failover" or disabled["private_ignores_old_failover"] != "old":
        raise RuntimeError("v2 local failover/private cache behavior changed")
    if disabled["write_error_get"] != "old" or not disabled["write_error_log_has_fixture_payload"]:
        raise RuntimeError("SDK log behavior changed; reevaluate sensitive logging policy")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", action="store_true")
    parser.add_argument("--version", choices=VERSIONS, action="append")
    parser.add_argument("--app-root", type=Path, help="also run the checked-out application integration test")
    args = parser.parse_args()
    if not args.run:
        parser.error("requires explicit --run on a disposable non-production Docker host")
    with tempfile.TemporaryDirectory(prefix="fresh112-snapshot-") as temporary:
        root = Path(temporary)
        bins = {v: root / v for v in ("v1", "v2")}
        for v in bins:
            # Build both pinned SDK versions from the nested module, not the
            # application binary/production environment.
            cmd(["go", "-C", str(HERE), "build", "-mod=readonly", "-o", str(bins[v]), "./" + v], timeout=180)
        for version in args.version or VERSIONS:
            result = matrix(version, bins, root / version, args.app_root)
            print(json.dumps({"server": version, "records": result}, indent=2), flush=True)


if __name__ == "__main__":
    main()
