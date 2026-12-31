#!/usr/bin/env python3
"""Plan backend deployment against the last successful CD run, not event.before."""

import json
import os
import re
import subprocess
import sys
import time

SERVICES = ("form", "gateway", "intro", "review", "schedule", "task", "user", "userauth")
GLOBAL_PATHS = ("go.mod", "go.sum", ".github/workflows/deploy.yaml", "deploy/script/backend_release.py", "deploy/script/backend_artifacts.py")


def api(path):
    for attempt in range(3):
        try:
            return json.loads(subprocess.check_output(["gh", "api", path], text=True, timeout=20))
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired, json.JSONDecodeError):
            if attempt == 2:
                raise
            time.sleep(2 ** (attempt + 1))


def history(repo, run_id, run_number, sha):
    # run_number is workflow-wide, including pull_request validation runs.
    # Keep all event types here so a PR run does not look like missing history.
    data = api(f"repos/{repo}/actions/workflows/deploy.yaml/runs?per_page=100")
    runs = data["workflow_runs"]
    current = next((run for run in runs if run["id"] == run_id), None)
    if current is None or not production_run(current) or current["run_number"] != run_number or current["head_sha"] != sha:
        # An ambiguous/old rerun must not publish a potentially stale revision.
        raise RuntimeError("Current run unavailable in recent main deployment history; refusing deployment")
    return runs


def production_run(run):
    """Only main pushes are eligible for production deployment."""
    return run["event"] == "push" and run["head_branch"] == "main"


def may_have_deployed(run, get_jobs):
    """Only a demonstrably pre-deploy cancellation/failure permits a narrow diff."""
    try:
        result = get_jobs(run["id"])
        jobs = result["jobs"]
        if result["total_count"] != len(jobs):
            return True
        for job in jobs:
            name = job["name"]
            if name == "deploy" or name.startswith("deploy ("):
                # A deploy job that started may have changed a service even if it failed.
                if job["conclusion"] != "skipped" and job["started_at"]:
                    return True
        return False
    except (KeyError, TypeError, ValueError, subprocess.CalledProcessError, subprocess.TimeoutExpired):
        return True


def ensure_fresh(runs, run_number, attempt, get_jobs):
    for run in runs:
        if run["run_number"] <= run_number or not production_run(run):
            continue
        # Rerunning an obsolete run (including failed jobs only) can reuse an old
        # plan/artifacts. The newest run must reconcile instead.
        if attempt > 1:
            raise RuntimeError("A newer main deployment exists; rerun the newest revision instead")
        if run["status"] == "completed" and (
            run["conclusion"] == "success" or may_have_deployed(run, get_jobs)
        ):
            raise RuntimeError("A newer revision may already be deployed; refusing stale deployment")


def baseline_for(runs, run_number, attempt, get_jobs):
    ensure_fresh(runs, run_number, attempt, get_jobs)
    if attempt > 1:
        return None, "rerun: reconcile all services"
    earlier = [r for r in runs if r["run_number"] < run_number]
    successful = [r for r in earlier if production_run(r) and r["status"] == "completed" and r["conclusion"] == "success"]
    if not successful:
        return None, "no successful deployment in visible history"
    baseline = max(successful, key=lambda r: r["run_number"])
    between = [r for r in earlier if r["run_number"] > baseline["run_number"]]
    expected = set(range(baseline["run_number"] + 1, run_number))
    if {r["run_number"] for r in between} != expected:
        return None, "incomplete deployment history"
    for run in between:
        # PR validation cannot deploy or become the production baseline.
        if not production_run(run):
            continue
        if run["status"] != "completed" or may_have_deployed(run, get_jobs):
            return None, "intervening run may have partially deployed"
    return baseline["head_sha"], "last successful deployment"


def select_services(paths):
    if any(path in GLOBAL_PATHS or path.startswith("common/") for path in paths):
        return list(SERVICES)
    return [service for service in SERVICES if any(path.startswith(f"app/{service}/") for path in paths)]


def changed_paths(base, target):
    if not re.fullmatch(r"[0-9a-f]{40}", base):
        return None
    # Divergent history, e.g. a force push, requires full reconciliation.
    if subprocess.run(["git", "merge-base", "--is-ancestor", base, target], check=False).returncode != 0:
        return None
    raw = subprocess.check_output(["git", "diff", "--name-only", "--no-renames", "-z", base, target])
    return [os.fsdecode(path) for path in raw.split(b"\0") if path]


def main():
    mode = sys.argv[1]
    sha = os.environ["GITHUB_SHA"]
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise RuntimeError("Invalid target SHA")
    if mode == "validation":
        # A PR validating this pipeline always builds all contexts; never deploys.
        services, reason = list(SERVICES), "pull request pipeline validation"
    else:
        repo = os.environ["GITHUB_REPOSITORY"]
        number, attempt, run_id = (int(os.environ[k]) for k in ("GITHUB_RUN_NUMBER", "GITHUB_RUN_ATTEMPT", "GITHUB_RUN_ID"))
        runs = history(repo, run_id, number, sha)

        def get_jobs(prior_id):
            return api(f"repos/{repo}/actions/runs/{prior_id}/jobs?filter=all&per_page=100")

        if mode == "guard":
            ensure_fresh(runs, number, attempt, get_jobs)
            print("Production deployment revision is current.")
            return
        if mode != "plan":
            raise RuntimeError(f"Invalid release mode: {mode}")
        baseline, reason = baseline_for(runs, number, attempt, get_jobs)
        paths = changed_paths(baseline, sha) if baseline else None
        if baseline and paths is None:
            reason = "baseline not an ancestor; reconcile all services"
        services = select_services(paths) if paths is not None else list(SERVICES)
        print(f"Baseline: {baseline or 'full reconciliation'}")
    print(f"Reason: {reason}; services: {', '.join(services) or '(none)'}")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as out:
        out.write(f"services={json.dumps(services, separators=(',', ':'))}\nversion={sha[:7]}\n")


if __name__ == "__main__":
    main()
