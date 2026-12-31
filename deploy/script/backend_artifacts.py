#!/usr/bin/env python3
"""Bind a batch deployment to the manifest digests produced by successful publish jobs."""

import argparse
import json
from pathlib import Path
import re

from backend_release import SERVICES

SHA = re.compile(r"[0-9a-f]{40}\Z")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}\Z")
SIZE_LIMIT = 20 * 1024**3


def record(service, sha, size, lines):
    if service not in SERVICES or not SHA.fullmatch(sha) or not 0 < size <= SIZE_LIMIT:
        raise ValueError("invalid publish artifact metadata")
    pattern = re.compile(rf"{sha[:7]}: digest: (sha256:[0-9a-f]{{64}}) size: [0-9]+")
    digests = [match[1] for line in lines if (match := pattern.fullmatch(line.strip()))]
    if len(digests) != 1:
        raise ValueError("successful push must report exactly one manifest digest")
    return {"service": service, "sha": sha, "digest": digests[0], "size": size}


def batch_args(selection, sha, run_number, workers, directory):
    if (not isinstance(selection, list) or not selection
            or not all(isinstance(s, str) and s in SERVICES for s in selection)
            or tuple(selection) != tuple(s for s in SERVICES if s in selection)
            or not SHA.fullmatch(sha) or not re.fullmatch(r"[1-9][0-9]{0,17}", run_number)
            or workers not in ("1", "2", "4")):
        raise ValueError("invalid batch plan")
    expected = {f"backend-digest-{s}.json" for s in selection}
    if {p.name for p in directory.iterdir()} != expected:
        raise ValueError("missing or unexpected published digest artifacts")
    args = ["batch", run_number, sha, workers]
    for service in selection:
        path = directory / f"backend-digest-{service}.json"
        if not path.is_file() or path.is_symlink() or path.stat().st_size > 1024:
            raise ValueError("invalid digest artifact file")
        data = json.loads(path.read_text())
        if (not isinstance(data, dict) or set(data) != {"service", "sha", "digest", "size"}
                or data["service"] != service or data["sha"] != sha
                or not isinstance(data["digest"], str) or not DIGEST.fullmatch(data["digest"])
                or type(data["size"]) is not int or not 0 < data["size"] <= SIZE_LIMIT):
            raise ValueError("published digest artifact doesn't match batch plan")
        args.extend((service, data["digest"], str(data["size"])))
    return args


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    publish = modes.add_parser("record")
    publish.add_argument("service")
    publish.add_argument("sha")
    publish.add_argument("size", type=int)
    publish.add_argument("push_log", type=Path)
    publish.add_argument("output", type=Path)
    deploy = modes.add_parser("batch")
    deploy.add_argument("services")
    deploy.add_argument("sha")
    deploy.add_argument("run_number")
    deploy.add_argument("workers")
    deploy.add_argument("directory", type=Path)
    args = parser.parse_args()
    try:
        if args.mode == "record":
            with args.push_log.open() as log:
                result = record(args.service, args.sha, args.size, log)
            args.output.write_text(json.dumps(result, separators=(",", ":")) + "\n")
        else:
            values = batch_args(json.loads(args.services), args.sha, args.run_number,
                                args.workers, args.directory)
            # All tokens are strictly validated and cannot contain shell metacharacters.
            print(" ".join(values))
    except (ValueError, OSError, TypeError):
        parser.error("invalid or unavailable publish digest artifact")


if __name__ == "__main__":
    main()
