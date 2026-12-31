# Backend CD

`deploy.yaml` separates compile/compress (matrix concurrency 4), image
packaging/publishing (matrix concurrency 2), and serial production SSH
deployment. Publish jobs start only after all selected compile jobs succeed;
deployment starts only after all selected images are published. The tar
artifacts preserve executable permissions and expire after seven days.

Main pushes serialize active production deployments. A release plans from the
last successful workflow revision rather than the push event's `before` SHA,
so changes in canceled waiting runs are included. Missing baseline, divergent
history, partial deployment, or a full rerun causes all services to reconcile.
The existing service-directory and common-package selection policy is retained;
cross-service package dependencies outside `common/` require explicit attention.

If a deploy fails, rerun all jobs on the newest main workflow run (not an older
revision). Failed-job-only reruns may reuse the earlier plan and artifacts;
if an artifact has expired, rerun all jobs. A partially deployed run is not
considered a successful baseline.

A PR changing the pipeline or planner builds all eight Docker contexts without
registry credentials, pushes, or SSH. Compare main run timings for compile,
publish and deploy after rollout; artifact transfer adds some overhead, and
ACR latency is still variable.

## Read-only deployment timing analysis (#111, phase 1)

Measure existing post-#108 **serial** deploy jobs without logging into the
production host or changing the restricted SSH command. The stdlib-only
Python 3.10+ parser consumes one job's timestamped Actions log (not a whole run of
interleaved jobs). For example, from the repository root:

```bash
set -o pipefail
# Full reconciliation, attempt 2:
gh run view 52753912678 -R Muxi-X/MuXiFresh-Be-2.0 \
  --job 163288596568 --log | python3 deploy/script/cd_timings.py

# JSON output for comparing runs:
gh run view 52753912678 -R Muxi-X/MuXiFresh-Be-2.0 \
  --job 163288596568 --log | python3 deploy/script/cd_timings.py --json

# Find the deploy job ID and elapsed job/step timestamps for another attempt:
gh api 'repos/Muxi-X/MuXiFresh-Be-2.0/actions/runs/RUN_ID/attempts/ATTEMPT/jobs?per_page=100' \
  --jq '.jobs[] | select(.name == "deploy") | {id,started_at,completed_at,steps}'
```

The parser recognizes the runner's `SERVICES_JSON` plan and per-service
`##[group]Deploy ...` / `Deployed ...` / `##[endgroup]` markers, plus
Compose `Pulling/Pulled` and `Recreate/Recreated` markers (the
`userauth` deployment uses Compose's `auth` service). It discards all
unrecognized log contents, including environment variables and image
references, from the report. Fractional timestamps are normalized to
microseconds for consistent Python 3.10+ parsing. Use an authenticated, read-only log retrieval
and avoid saving or sharing the raw Actions logs.

Interpretation:

- **Total** = service group start → end (includes SSH and orchestration).
- **Pull** = first-and-only matching service `Pulling` → `Pulled`;
  Docker's separate per-layer messages are not counted.
- **Recreate** = matching `Container ... Recreate` → `Recreated`.
- **Post-recreate → success** includes startup/readiness checks, cleanup
  and SSH return; it is **not** an independent readiness duration.
- **Other** = total minus the three non-overlapping observed intervals.
- Existing logs do not expose reliable rollback start/end markers, so
  rollback duration remains unknown; missing or repeated phase markers
  are not substituted with zero or guessed timings.

A truncated or failed run can still report intervals observed before the
failure, but cannot produce a complete comparison. The report classifies
scope from the **planned** service set, not how many groups happened to
finish, and only enables the benchmark when all planned groups succeeded
with complete, ordered markers. If a saved log lacks the plan, pass the
known planner order explicitly (e.g. `--expected-services form,userauth`);
otherwise scope is unknown. The JSON flags describe completeness; the CLI
exit code is not a deployment success or health check.

### Reproduced baseline (read-only historical log samples)

All three available successful post-#108 samples below are **full**
reconciliations; keep future daily incremental samples separate. Durations
are seconds. Job time includes setup/checkout/guard; service-group wall
time excludes that setup and job cleanup.

| Run/attempt (deploy job ID) | Job time | Service-group wall | Serial pull sum | 2-worker modeled saving | 4-worker modeled saving |
|---|---:|---:|---:|---:|---:|
| 52753912678/2 (163288596568) | 222 | 213.538 | 37.321 | 16.650 | 25.985 |
| 52763361612/1 (163313504136) | 201 | 194.368 | 34.185 | 16.658 | 20.468 |
| 52770679327/1 (163338018441) | 187 | 180.745 | 29.251 | 12.936 | 19.558 |

The optional model schedules the observed per-service pull durations onto
1, 2 or 4 workers in release order, **holding durations fixed**. It is an
idealized comparison, not measured registry/production performance or a
promise of savings: bandwidth contention, layer caching, parallelism
inside Docker, disk space and orchestration overhead are not modeled.
It suggests roughly 13–26 s of potential pull-phase savings in these
full-run samples, before overhead. A real benefit must be established by
a non-production bounded-concurrency benchmark.

### Remaining implementation gates

Do not widen sudo/SSH permissions or bypass the existing root-owned
deployment entry point to obtain those savings. Before implementing
parallel pre-pull, obtain and review the versioned restricted deployment
script/installation procedure separately (it is not part of this
repository), add explicit readiness/rollback start/end events, and validate:

1. Immutable image version/digest and disk reserve; verify all selected
   images pre-pulled successfully before touching any old container.
2. No duplicate network pulls during recreate, plus retained rollback
   images, locking, stale revision protection, and existing ordered
   readiness checks.
3. Reproducible non-production 1/2/4-pull tests (including throughput and
   actual Docker layer concurrency), failure before deployment, unready
   startup, rollback and interrupted retry. Compare daily incremental
   and full runs separately; production deployment reliability must not
   regress.

Nothing in this measurement step changes the production deployment workflow,
registry policy, or SSH account. The actual pre-pull optimization and the
adaptive publishing investigation remain open in #111.
