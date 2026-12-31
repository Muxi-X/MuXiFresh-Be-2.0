#!/usr/bin/env python3
"""Opt-in, isolated loopback Docker push/pull comparison (not a remote ACR benchmark)."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import io
import json
import os
import random
import re
import subprocess
import sys
import tarfile
import time
import urllib.request
import uuid

DOCKER = ["docker", "-H", "unix:///var/run/docker.sock"]


def docker(*args, data=None, check=True):
    env = {key: value for key, value in os.environ.items()
           if key not in ("DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH")}
    result = subprocess.run([*DOCKER, *args], input=data, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, env=env, timeout=120)
    if check and result.returncode:
        raise RuntimeError(f"local docker {args[0]} failed")
    return result.stdout.decode(errors="replace").strip(), result.returncode


def cleanup_local(commands, *, run=None):
    """Attempt every exact fixture cleanup even after a local CLI error/timeout."""
    failures = []
    for command in commands:
        try:
            (run or docker)(*command, check=False)
        except (OSError, subprocess.TimeoutExpired) as exc:
            failures.append(f"{command[0]} {command[-1]}: {type(exc).__name__}")
    if failures:
        message = "local fixture cleanup incomplete: " + "; ".join(failures)
        if sys.exc_info()[0] is not None:
            # Preserve the original test/benchmark failure as the primary error.
            print(message, file=sys.stderr)
        else:
            raise RuntimeError(message)


def synthetic_tar(size, seed):
    payload = random.Random(seed).randbytes(size)
    stream = io.BytesIO()
    entry = tarfile.TarInfo("fixture.bin")
    entry.size = len(payload)
    with tarfile.open(fileobj=stream, mode="w") as archive:
        archive.addfile(entry, io.BytesIO(payload))
    return stream.getvalue()


def parallel(items, workers, action):
    start = time.monotonic()
    with ThreadPoolExecutor(max_workers=workers) as pool:
        result = list(pool.map(action, items))
    return time.monotonic() - start, result


def benchmark(size_mib, image_count):
    # Require an already-present registry image; no external pull.
    docker("image", "inspect", "registry:2")
    name = "fresh111-bench-" + uuid.uuid4().hex[:12]
    refs = set()
    digests = set()
    try:
        # Use our unique name for cleanup even if Docker run times out after
        # the daemon has already created the container.
        docker("run", "--pull", "never", "--rm", "-d", "--name", name,
               "-p", "127.0.0.1::5000", "registry:2")
        binding = docker("port", name, "5000/tcp")[0]
        if not re.fullmatch(r"127\.0\.0\.1:[0-9]+", binding):
            raise RuntimeError("unexpected local registry binding")
        for _ in range(30):
            try:
                with urllib.request.urlopen(f"http://{binding}/v2/", timeout=1) as response:
                    if response.status == 200:
                        break
            except OSError:
                time.sleep(0.2)
        else:
            raise RuntimeError("loopback registry unavailable")
        trials = []
        expected_bytes = size_mib * 1024**2 * image_count
        for workers in (1, 2, 4):
            tags = [f"{binding}/{name}/w{workers}-{n}:fixture" for n in range(image_count)]
            refs.update(tags)
            for n, tag in enumerate(tags):
                # Equal payload sizes, distinct deterministic incompressible data.
                docker("import", "-", tag, data=synthetic_tar(size_mib * 1024**2, workers * 100 + n))

            def push(tag):
                output = docker("push", tag)[0]
                found = re.findall(r"^fixture: digest: (sha256:[0-9a-f]{64}) size: \d+$",
                                   output, re.MULTILINE)
                if len(found) != 1 or "Layer already exists" in output:
                    raise RuntimeError("expected a unique cold synthetic upload")
                return tag.rsplit(":", 1)[0] + "@" + found[0]

            push_seconds, pulled_refs = parallel(tags, workers, push)
            digests.update(pulled_refs)
            for ref in [*tags, *pulled_refs]:
                docker("image", "rm", ref, check=False)
            for ref in [*tags, *pulled_refs]:
                if docker("image", "inspect", ref, check=False)[1] == 0:
                    raise RuntimeError("synthetic image reference still locally cached")
            pull_seconds, _ = parallel(pulled_refs, workers, lambda ref: docker("pull", ref))
            trials.append({
                "workers": workers, "payload_bytes": expected_bytes,
                "push_seconds": round(push_seconds, 3), "pull_seconds": round(pull_seconds, 3),
                "push_payload_mib_per_s": round(expected_bytes / 1024**2 / push_seconds, 2),
                "pull_payload_mib_per_s": round(expected_bytes / 1024**2 / pull_seconds, 2),
            })
            for ref in pulled_refs:
                docker("image", "rm", ref, check=False)
        return trials
    finally:
        # Only exact unique benchmark references and its own container are removed.
        cleanup_local([*(("image", "rm", ref) for ref in sorted(refs | digests)),
                       ("rm", "-f", name)])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", action="store_true", help="explicit local Docker resource use")
    parser.add_argument("--size-mib", type=int, choices=range(1, 33), default=8)
    parser.add_argument("--images", type=int, choices=range(4, 9), default=4)
    args = parser.parse_args()
    if not args.run:
        parser.error("requires --run on an isolated non-production Docker host")
    print(json.dumps({
        "scope": "loopback only; synthetic single-layer images; not ACR throughput",
        "trials": benchmark(args.size_mib, args.images),
    }, indent=2))


if __name__ == "__main__":
    main()
