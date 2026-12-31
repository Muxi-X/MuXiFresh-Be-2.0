#!/usr/bin/env python3
"""Read existing serial backend CD logs; never contact or deploy to production."""

import argparse
from dataclasses import dataclass, field
from datetime import datetime
import json
import re
import sys

from backend_release import SERVICES

SERVICE_NAMES = "|".join(SERVICES)
LOG_LINE = re.compile(
    r"^(?:[^\t]+\t[^\t]+\t)?\ufeff?"
    r"(?P<time>\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z)[ \t](?P<message>.*)$"
)
GROUP_START = re.compile(rf"##\[group\]Deploy ({SERVICE_NAMES})")
PLAN = re.compile(r"SERVICES_JSON:\s*(\[.*\])")
ANSI_CSI = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
PHASE_ORDER = ("pull_start", "pull_end", "recreate_start", "recreate_end", "success")
ALIASES = {"userauth": "auth"}  # Compose service name, not the release planner name.


def selected_services(value):
    """Only known, distinct planner services; don't interpret arbitrary log text."""
    if (
        not isinstance(value, list)
        or not value
        or not all(isinstance(item, str) and item in SERVICES for item in value)
        or len(set(value)) != len(value)
    ):
        raise ValueError("invalid service selection")
    return tuple(value)


def parse_timestamp(value):
    """Normalize Actions' fractional precision for Python 3.10's ISO parser."""
    whole, separator, fraction = value[:-1].partition(".")
    if separator:
        # datetime has microsecond precision; preserve line order separately.
        whole += "." + fraction[:6].ljust(6, "0")
    return datetime.fromisoformat(whole + "+00:00")


def seconds(start, end):
    if start is None or end is None or end < start:
        return None
    return (end - start).total_seconds()


@dataclass
class ServiceTiming:
    service: str
    start: datetime
    end: datetime | None = None
    markers: dict[str, list[datetime]] = field(default_factory=dict)
    marker_order: list[str] = field(default_factory=list)
    invalid_order: bool = False
    _last_timestamp: datetime | None = None

    def observe(self, message, ts):
        if self._last_timestamp is not None and ts < self._last_timestamp:
            self.invalid_order = True
        self._last_timestamp = ts
        compose = re.escape(ALIASES.get(self.service, self.service))
        patterns = {
            "pull_start": rf"{compose}\s+Pulling",
            "pull_end": rf"{compose}\s+Pulled",
            "recreate_start": rf"Container\s+{compose}\s+Recreate",
            "recreate_end": rf"Container\s+{compose}\s+Recreated",
            "success": rf"Deployed {re.escape(self.service)}",
        }
        for marker, pattern in patterns.items():
            if re.fullmatch(pattern, message):
                self.markers.setdefault(marker, []).append(ts)
                self.marker_order.append(marker)
                break

    def finish(self, timestamp):
        if timestamp < self.start or (
            self._last_timestamp is not None and timestamp < self._last_timestamp
        ):
            self.invalid_order = True
        self.end = timestamp

    def unique(self, marker):
        values = self.markers.get(marker, [])
        return values[0] if len(values) == 1 else None

    def duration(self, start, end):
        first, last = self.unique(start), self.unique(end)
        if (self.invalid_order or first is None or last is None
                or self.marker_order.index(start) >= self.marker_order.index(end)):
            return None
        return seconds(first, last)

    def report(self):
        total = None if self.invalid_order else seconds(self.start, self.end)
        success = self.unique("success")
        succeeded = (
            not self.invalid_order
            and self.end is not None
            and success is not None
            and self.start <= success <= self.end
        )
        status = (
            "succeeded" if succeeded else
            "incomplete" if self.end is None else
            "unconfirmed"
        )
        pull = self.duration("pull_start", "pull_end")
        recreate = self.duration("recreate_start", "recreate_end")
        post_recreate = self.duration("recreate_end", "success") if succeeded else None
        # Overlapping or out-of-order intervals are not a valid serial-deploy sample.
        phases = [self.unique(key) for key in PHASE_ORDER]
        serial = (
            succeeded and tuple(self.marker_order) == PHASE_ORDER
            and all(phase is not None for phase in phases)
            and self.start <= phases[0]
            and all(a <= b for a, b in zip(phases, phases[1:]))
            and phases[-1] <= self.end
        )
        other = max(0.0, total - pull - recreate - post_recreate) if serial else None
        return {
            "service": self.service,
            "status": status,
            "total_seconds": total,
            "pull_seconds": pull,
            "recreate_seconds": recreate,
            # This includes startup/readiness/cleanup/SSH return, not only readiness.
            "post_recreate_to_success_seconds": post_recreate,
            "other_seconds": other,
            # Existing remote script has no verified rollback timestamp contract.
            "rollback_seconds": None,
            "timing_complete": serial,
        }


def simulate_pull_workers(durations, workers):
    """Idealized list scheduling of measured pulls, holding duration fixed.

    This is arithmetic over observed durations, not a network performance test.
    """
    slots = [0.0] * workers
    for duration in durations:
        slot = min(range(workers), key=slots.__getitem__)
        slots[slot] += duration
    return max(slots)


def analyze(lines, expected=None):
    """Parse one serial deploy job, using its actual planned service list if present."""
    plan = selected_services(list(expected)) if expected is not None else None
    plan_conflict = False
    samples = []
    current = None
    nested_depth = 0

    for line in lines:
        matched = LOG_LINE.fullmatch(line.rstrip("\r\n"))
        if not matched:
            continue
        try:
            timestamp = parse_timestamp(matched["time"])
        except ValueError:
            continue
        message = ANSI_CSI.sub("", matched["message"]).strip()

        if message.startswith("SERVICES_JSON:"):
            try:
                selection = PLAN.fullmatch(message)
                if selection is None:
                    raise ValueError("unparseable selection")
                parsed = selected_services(json.loads(selection[1]))
            except (ValueError, TypeError):
                plan_conflict = True
            else:
                if plan is not None and plan != parsed:
                    plan_conflict = True
                else:
                    plan = parsed

        group = GROUP_START.fullmatch(message)
        if group:
            # A second service group without closing the first indicates truncation.
            if current is not None:
                samples.append(current)
            current = ServiceTiming(group[1], timestamp, _last_timestamp=timestamp)
            nested_depth = 0
            continue
        if current is None:
            continue

        if message.startswith("##[group]"):
            nested_depth += 1
        elif message == "##[endgroup]":
            if nested_depth:
                nested_depth -= 1
            else:
                current.finish(timestamp)
                samples.append(current)
                current = None
                continue
        current.observe(message, timestamp)

    if current is not None:
        samples.append(current)
    rows = [sample.report() for sample in samples]
    observed = tuple(row["service"] for row in rows)
    scope = "unknown" if plan is None or plan_conflict else (
        "full" if set(plan) == set(SERVICES) else "incremental"
    )
    nonoverlapping = all(
        a.end is not None and a.end <= b.start for a, b in zip(samples, samples[1:])
    )
    coverage_complete = (
        plan is not None and not plan_conflict and plan == observed and nonoverlapping
        and bool(rows) and all(row["status"] == "succeeded" for row in rows)
    )
    timing_complete = coverage_complete and all(row["timing_complete"] for row in rows)
    benchmark = None
    if timing_complete:
        pulls = [row["pull_seconds"] for row in rows]
        serial = sum(pulls)
        benchmark = {
            "assumption": "fixed observed pull durations; no contention, cache or orchestration changes",
            "serial_pull_seconds": serial,
            "worker_models": [
                {
                    "workers": workers,
                    "simulated_makespan_seconds": simulate_pull_workers(pulls, workers),
                    "simulated_saving_seconds": serial - simulate_pull_workers(pulls, workers),
                }
                for workers in (1, 2, 4)
            ],
        }

    return {
        "scope": scope,
        "planned_services": list(plan) if plan is not None and not plan_conflict else None,
        "coverage_complete": coverage_complete,
        "timing_complete": timing_complete,
        "service_group_wall_seconds": seconds(samples[0].start, samples[-1].end) if coverage_complete else None,
        "services": rows,
        "pull_model": benchmark,
    }


def markdown(report):
    def fmt(value):
        return "—" if value is None else f"{value:.3f}"

    lines = [
        f"Scope: **{report['scope']}**; all planned services succeeded: "
        f"**{str(report['coverage_complete']).lower()}**; complete phase timings: "
        f"**{str(report['timing_complete']).lower()}**.",
        "",
        "Service-group wall time: " + fmt(report["service_group_wall_seconds"]) + " s",
        "",
        "| Service | Status | Total (s) | Pull (s) | Recreate (s) | Post-recreate → success (s) | Other (s) | Rollback (s) |",
        "|---|---|---:|---:|---:|---:|---:|---:|",
    ]
    for row in report["services"]:
        cols = [fmt(row[key]) for key in (
            "total_seconds", "pull_seconds", "recreate_seconds",
            "post_recreate_to_success_seconds", "other_seconds", "rollback_seconds"
        )]
        lines.append("| " + " | ".join([row["service"], row["status"], *cols]) + " |")
    lines += [
        "",
        "— = unobservable, incomplete, or ambiguous. Post-recreate → success also includes "
        "startup, cleanup and SSH return; it is not pure readiness time. Rollback duration "
        "cannot be inferred from these existing markers.",
    ]
    model = report["pull_model"]
    if model is not None:
        lines += [
            "",
            "**Idealized pre-pull model (not a measured speedup):** " + model["assumption"] + ".",
            "",
            "| Workers | Simulated pull makespan (s) | Simulated saving (s) |",
            "|---:|---:|---:|",
        ]
        for row in model["worker_models"]:
            lines.append(f"| {row['workers']} | {fmt(row['simulated_makespan_seconds'])} | {fmt(row['simulated_saving_seconds'])} |")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true", help="emit machine-readable report")
    parser.add_argument(
        "--expected-services",
        help="comma-separated planner service order if SERVICES_JSON is absent from saved logs",
    )
    args = parser.parse_args()
    expected = args.expected_services.split(",") if args.expected_services else None
    try:
        report = analyze(sys.stdin, expected)
    except ValueError:
        parser.error("invalid expected service selection")
    print(json.dumps(report, indent=2) if args.json else markdown(report))


if __name__ == "__main__":
    main()
