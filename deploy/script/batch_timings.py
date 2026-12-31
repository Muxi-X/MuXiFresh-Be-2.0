#!/usr/bin/env python3
"""Read controlled root-script phase events from one batch deploy job's Actions log."""

import json
import sys

from backend_release import SERVICES
from cd_timings import ANSI_CSI, LOG_LINE, PLAN, selected_services

PHASES = {
    "pull", "recreate", "container_stable", "rollback", "recovery_rollback",
}
BATCH_PHASES = {"prepull", "deployment"}
PREFIX = "FRESH_BACKEND_EVENT "


def analyze(lines):
    plan = None
    conflict = False
    records = []
    deployed = []
    failed = False
    invalid = False
    for line in lines:
        match = LOG_LINE.fullmatch(line.rstrip("\r\n"))
        if not match:
            continue
        msg = ANSI_CSI.sub("", match["message"]).strip()
        if msg.startswith("SERVICES_JSON:"):
            try:
                selection = PLAN.fullmatch(msg)
                if selection is None:
                    raise ValueError
                value = selected_services(json.loads(selection[1]))
                if plan is not None and plan != value:
                    conflict = True
                else:
                    plan = value
            except (ValueError, TypeError):
                conflict = True
        if not msg.startswith(PREFIX):
            continue
        try:
            event = json.loads(msg[len(PREFIX):])
        except ValueError:
            invalid = True
            continue
        if not isinstance(event, dict):
            invalid = True
            continue
        service, kind = event.get("service"), event.get("event")
        if kind == "deployment_failed":
            failed = True
        elif kind == "deployed":
            if service not in SERVICES:
                invalid = True
            else:
                deployed.append(service)
        elif kind == "end":
            name, status, elapsed = event.get("phase"), event.get("status"), event.get("elapsed_ms")
            valid_phase = isinstance(name, str) and (
                (service in SERVICES and name in PHASES) or (service == "batch" and name in BATCH_PHASES)
            )
            if (not valid_phase or status not in ("ok", "failed")
                    or type(elapsed) is not int or not 0 <= elapsed <= 24 * 3600 * 1000):
                invalid = True
                continue
            records.append({"service": service, "phase": name, "status": status, "elapsed_ms": elapsed})
            if status == "failed":
                failed = True
    batch = [r for r in records if r["service"] == "batch"]
    scope = "unknown" if plan is None or conflict else (
        "full" if set(plan) == set(SERVICES) else "incremental"
    )
    complete = (
        plan is not None and not conflict and not failed and not invalid and tuple(deployed) == plan
        and [r["phase"] for r in batch] == ["prepull", "deployment"]
        and all(r["service"] in (*plan, "batch") or r["phase"] == "recovery_rollback" for r in records)
        and all([r["phase"] for r in records if r["service"] == service and r["phase"] != "recovery_rollback"]
                == ["pull", "recreate", "container_stable"] for service in plan)
    )
    return {
        "scope": scope, "complete": complete, "deployed": deployed,
        "phase_records": records,
        "container_stable_is_application_readiness": False,
    }


if __name__ == "__main__":
    print(json.dumps(analyze(sys.stdin), indent=2))
