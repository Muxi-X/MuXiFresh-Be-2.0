#!/usr/bin/env python3
"""Summarize existing publish job logs without echoing registry names or raw messages."""

import json
import re
import sys

from cd_timings import ANSI_CSI, LOG_LINE, parse_timestamp

ATTEMPT = re.compile(r"Push attempt ([1-5])/5\.\.\.")
SUCCESS = re.compile(r"Push succeeded on attempt ([1-5])!")
LAYER = re.compile(r"[0-9a-f]{12,64}: (Pushed|Layer already exists)")
RATE = re.compile(r"429 Too Many Requests|toomanyrequests|HTTP(?:/[0-9.]+)?[: ]+429\b", re.I)
SERVER = re.compile(r"\b5\d\d (?:Internal Server Error|Bad Gateway|Service Unavailable|Gateway Timeout)|HTTP(?:/[0-9.]+)?[: ]+5\d\d\b", re.I)
TIMEOUT = re.compile(r"deadline exceeded|\bi/o timeout\b|handshake timeout|timed out", re.I)
RESET = re.compile(r"connection (?:reset|refused)|unexpected EOF|broken pipe", re.I)


def summarize(lines):
    attempts = []
    current = None
    start = end = None
    for line in lines:
        match = LOG_LINE.fullmatch(line.rstrip("\r\n"))
        if not match:
            continue
        try:
            stamp = parse_timestamp(match["time"])
        except ValueError:
            continue
        msg = ANSI_CSI.sub("", match["message"]).strip()
        attempt = ATTEMPT.fullmatch(msg)
        if attempt:
            if start is None:
                start = stamp
            current = {
                "number": int(attempt[1]), "pushed_layers": 0, "cached_layers": 0,
                "rate_limit_signals": 0, "server_error_signals": 0,
                "timeout_signals": 0, "connection_signals": 0,
            }
            attempts.append(current)
            continue
        if current is None:
            continue
        successful = SUCCESS.fullmatch(msg)
        if successful:
            if int(successful[1]) == current["number"]:
                end = stamp
            break
        layer = LAYER.fullmatch(msg)
        if layer:
            key = "pushed_layers" if layer[1] == "Pushed" else "cached_layers"
            current[key] += 1
        for key, pattern in (
            ("rate_limit_signals", RATE), ("server_error_signals", SERVER),
            ("timeout_signals", TIMEOUT), ("connection_signals", RESET),
        ):
            current[key] += int(bool(pattern.search(msg)))
    return {
        "succeeded": start is not None and end is not None and end >= start,
        "attempts": attempts,
        "push_elapsed_seconds": (end - start).total_seconds() if start is not None and end is not None and end >= start else None,
        # Per-layer terminal messages are not network byte measurements.
        "uploaded_bytes": None,
        "transport_throughput": None,
    }


if __name__ == "__main__":
    print(json.dumps(summarize(sys.stdin), separators=(",", ":")))
