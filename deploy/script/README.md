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

## Digest-bound batch deployment (#111, implementation)

This implements the bounded pre-pull option; **the existing production
entry point is not installed by this PR**. The repository workflow captures
`FRESH_BACKEND_BATCH_DEPLOY` once in the release planner job; absent/false
keeps the current per-service SSH calls. Once an administrator installs the
reviewed root script and opts in, the same fixed sudo path receives one
strictly validated batch command. Set `FRESH_BACKEND_PULL_WORKERS` to
`2` initially (allowed: `1`, `2`, `4`). Do not increase concurrency
on the production host solely because a local benchmark is faster.

### Contract and failure model

- The successful push writes one small artifact per selected service:
  full Git SHA, service, registry manifest digest parsed from Docker's
  successful push response, and uncompressed image size. The deploy job
  verifies the exact artifact set and SHA, then passes only validated
  service names, digest, sizes, workflow run number and full SHA over the
  pinned SSH connection. The workflow's existing stale-run guard remains.
  PR workflows do not upload these artifacts, push, or SSH. The publish
  matrix itself stays at concurrency 2. In opt-in mode, helper checkout and
  digest-artifact transfer add overhead; a single-service release has no
  parallelism benefit.
- The installed `fresh_deploy_backend.py` is root-owned, Python 3.10+
  stdlib-only, with a fixed deployment directory and local Docker socket.
  It independently validates all args and acquires the same
  `.fresh-deploy.lock` used by the frontend script, from recovery and
  preflight through all pulls and serial recreates. The server's persisted
  high-water mark rejects older workflow run numbers and conflicting SHAs;
  the same run and full SHA may be retried. This is a stale CI-run guard,
  not cryptographic authorization for an attacker who already holds the
  authorized deployment SSH key.
- For each selected service, resolve its versioned Compose image using a
  process-only version override; never change the shared `.env` during
  pre-pull. Pull its exact `repository@sha256:...` into the daemon with
  a bounded worker pool, and inspect the resulting local immutable image
  ID. All pulls must succeed; check each resolved image again before
  changing any service. The shared lock serializes local deployers;
  out-of-band Docker/tag changes by administrators must also respect it.
- Only after pre-pull, take the original service order, retag the verified
  local ID to the release tag, atomically change that service's version
  key, and run `docker compose up -d --no-deps --no-build --pull never`.
  No dependency service is started or rebuilt implicitly; dependencies
  must already be deployed. Compare the actual running container's
  immutable `.Image` with the pre-pulled ID. Preserve the existing stability
  gate (running, not restarting, stable restart count and container
  identity after three seconds), additionally requiring Docker
  `healthy` if a healthcheck is configured. Existing production containers
  have no Docker healthchecks; **this is container stability, not proven
  application readiness**.
- Before changing each service, preserve the old locally available image
  ID (including on a same-tag retry), and write an atomic mode-0600
  rollback journal of only service, previous version key value/presence,
  and previous image ID. It does not contain `.env` contents, passwords
  or registry credentials. If recreate/stability fails, restore that
  version and image using local retagging and `--pull never`, or remove
  only the originally absent container. The current service's journal is
  cleared only after commit or successful rollback. A failed rollback
  leaves the journal for recovery; the next accepted invocation recovers
  before new work. If stopped across a service boundary, previously
  committed services remain; later services are not attempted, and the
  failed-run planner reconciles on the next run. There is no misleading
  whole-batch transactional rollback claim.
- SIGTERM/SIGHUP/INT interrupt handling and command timeouts stop/reap the
  local Docker CLI processes. The same lock file description is inherited
  by each Docker CLI child so a SIGKILL of the root script cannot let a
  competing deploy race that surviving child. A disconnected session or
  SIGKILL can still leave daemon-side operations in progress; the durable
  journal makes the next run attempt recovery, and a failed recovery stops
  deployment rather than hiding the problem. Do not manually edit the
  journal or version keys while a worker holds the lock.
- Reserve at least 4 GiB plus twice the sum of published uncompressed
  image sizes **before** pulling, then recheck at least 4 GiB before
  switching containers. Check DockerRootDir and the standard containerd
  data directory (if present) separately; confirm any nonstandard
  containerd root's filesystem before migration. This is a conservative
  estimate, not a filesystem quota; other host workloads may consume disk
  concurrently. There is **no global `docker image prune -a`**. Hold the
  previous image with a local service-specific rollback tag. Keep up to
  two generations of image metadata created by digest mode; after the
  whole successful batch, attempt exact stale tag/digest cleanup without
  force, only if the ID matches the recorded value and no current/previous
  managed release or container references it. Obsolete exact refs stay in a
  durable pending cleanup list until removal/absence is confirmed; if a
  later service fails, the next accepted run recovers its journal and retries
  pending cleanup before checking available disk. Never delete unrelated
  images or historical unmanaged tags. Failed/staged pulls and skipped
  cleanup may leave cache: when reserve is insufficient, an administrator
  must review exact service tags/digests, check container IDs and remove
  only confirmed unreferenced stale refs. Other root-wide GC must respect
  the deploy lock and rollback retention; backend deployment no longer
  prunes other projects' images.

### Installation and rollback (administrator approval required)

The script in this repository is a review artifact, not a remotely
executable updater. **Do not install or enable it automatically on
merge.** Use an approved maintenance window; let active/queued CD jobs
finish, ensure the frontend deployment is idle, and keep
`FRESH_BACKEND_BATCH_DEPLOY` unset/false until the host installation is
verified.

1. Verify the reviewed commit's script, Python 3.10+, Docker/Compose
   versions and storage, and the existing root-only deployment directory
   ownership. In read-only checks on the current host, the existing entry
   point is `root:root 0755`, `.env` and lock are root-only, the eight
   configured service refs match their actual container refs, and images
   all exist locally. Docker 29.1.3/Compose 2.40.3 support the required
   commands. Both Docker and containerd data are on the same filesystem:
   about 20.0 GiB free at the check; the eight existing image sizes total
   about 516 MiB. Do not read or export secret config.
2. As root, under the shared lock, verify no existing
   `.env.backend-bak` or `.fresh-backend-journal.json`. Back up the
   installed script outside the checkout with mode 0755/root ownership.
   Install the reviewed file atomically (a root-owned temporary file in
   `/usr/local/sbin`, then rename it to the same permitted
   `/usr/local/sbin/fresh-deploy-backend`). The existing sudo rule and
   pinned SSH key do not change. For example, only after checksum/content
   verification of the root-staged file:
   ```bash
   flock -x /root/fresh-dp/.fresh-deploy.lock bash -ce '
     test ! -e /root/fresh-dp/.env.backend-bak
     test ! -e /root/fresh-dp/.fresh-backend-journal.json
     # Preserve the original rollback script across repeated installations.
     if [ ! -e /root/fresh-deploy-backend.pre-batch ] && [ ! -L /root/fresh-deploy-backend.pre-batch ]; then
       install -o root -g root -m 0755 /usr/local/sbin/fresh-deploy-backend \
         /root/fresh-deploy-backend.pre-batch
     fi
     test -f /root/fresh-deploy-backend.pre-batch
     test ! -L /root/fresh-deploy-backend.pre-batch
     test "$(stat -c "%U:%G %a" /root/fresh-deploy-backend.pre-batch)" = "root:root 755"
     install -o root -g root -m 0755 /root/reviewed/fresh_deploy_backend.py \
       /usr/local/sbin/.fresh-deploy-backend.next
     mv -f /usr/local/sbin/.fresh-deploy-backend.next /usr/local/sbin/fresh-deploy-backend
   '
   stat -c "%U:%G %a" /usr/local/sbin/fresh-deploy-backend
   ```
3. Enable the repo variable `FRESH_BACKEND_BATCH_DEPLOY=true` and
   `FRESH_BACKEND_PULL_WORKERS=2`. Re-run **all jobs of the newest main
   run** or create a new legitimate main deployment so the image digest
   artifacts are produced with the same captured mode. Do not reuse
   failed-only jobs/artifacts from a pre-opt-in run. Monitor structured
   phase events, all eight container IDs/health, and separately verify
   the public gateway `/health` returns HTTP 200 via the known production
   URL (read-only smoke; no real user registration/email).
4. The first accepted batch creates a high-water mark; subsequent legacy
   two-argument calls deliberately fail rather than bypass it. To revert
   the **flag** safely: unset/disable it, wait for all CD jobs to stop,
   verify any pending journal is recovered, and as administrator move the
   epoch metadata aside under the same lock. **Do not** simply flip the
   repo flag while batch work is active. If recovery is required and no
   suitable batch rerun is available, the administrator can run the
   reviewed installed rollback logic directly, not through the restricted
   sudo entry point:
   ```bash
   /usr/bin/python3 -I - <<'PY'
   import os, runpy
   os.umask(0o077)
   ns = runpy.run_path("/usr/local/sbin/fresh-deploy-backend", run_name="maintenance")
   directory = ns["DEPLOY_DIR"]
   deployment = ns["Deployment"](directory, ns["Docker"](directory))
   with deployment.locked():
       deployment.rollback(recovering=True)
   PY
   flock -x /root/fresh-dp/.fresh-deploy.lock bash -ce '
     test ! -e /root/fresh-dp/.fresh-backend-journal.json
     test ! -e /root/fresh-dp/.env.backend-bak
     if test -e /root/fresh-dp/.fresh-backend-epoch.json; then
       mv /root/fresh-dp/.fresh-backend-epoch.json \
          /root/fresh-dp/.fresh-backend-epoch.disabled-$(date -u +%Y%m%dT%H%M%SZ)
     fi
     test ! -e /root/fresh-dp/.fresh-backend-epoch.json
   '
   ```
   The verified new installed script now accepts legacy calls again (they
   still have local rollback/stability protections but no published digest
   or server high-water mark); CI's original stale-run guard remains.
   Alternatively the administrator may restore the backed-up old script
   under lock, with the same journal and idle-CD checks. Re-enable batch
   only through a fresh legitimate main run. If rollback recovery cannot
   verify the old container, stop here and investigate; never clear the
   journal just to allow a newer release.

### Measurements and the publish decision

Reproduce the isolated command-level and real local Docker tests:
```bash
python3 -m unittest discover -s deploy/script -p 'test_*.py'
# Opt-in on a non-production local Docker host with existing registry:2 and Go:
FRESH_BACKEND_TEST_DOCKER=1 python3 -m unittest discover -s deploy/script \
  -p 'test_fresh_deploy_backend_docker.py'
python3 deploy/script/registry_benchmark.py --run --size-mib 8 --images 4
```

The real Compose test uses a unique project, a temporary loopback registry,
and a static synthetic Go executable, no external pull, no production data.
It verifies actual digest-to-running-container identity for a two-service
batch and rollback from an exited container to the previous local image.
The benchmark creates four distinct 8 MiB deterministic incompressible
layers for each worker count, pushes to the local registry, removes its
own local image references, then pulls by digest. It cleans only its
unique benchmark refs/container. Example on the local development machine:

| Workers | Push wall (s) | Logical payload MiB/s | Pull wall (s) | Logical payload MiB/s |
|---:|---:|---:|---:|---:|
| 1 | 0.674 | 47.48 | 1.338 | 23.91 |
| 2 | 0.477 | 67.04 | 1.216 | 26.32 |
| 4 | 0.356 | 89.84 | 1.119 | 28.60 |

This is one **loopback mechanism** comparison, not WAN/ACR bandwidth or
proof of cold daemon layer eviction. Image reference inspection verifies
that local refs were removed, not that every underlying blob was evicted.
Logical payload throughput is not measured transport bytes.

Additional production historical samples, read-only:

| Run | Scope | Deploy job/group wall (s) | Serial pull (s) | 2/4-worker ideal modeled saving (s) |
|---|---|---:|---:|---:|
| 52936471438/1 | full | group 176.566 | 30.304 | 13.571 / 21.010 |
| 52939389195/1 | incremental (userauth) | job 32 / group 21.922 | 3.622 | 0 / 0 |

Use the existing `cd_timings.py` for old serial-run logs. New batch runs
emit only controlled `FRESH_BACKEND_EVENT` JSON with monotonic start/end
and status for pull, recreate, container stability, rollback (including
failed attempts), plus whole-batch pre-pull and deployment. Stream one
deploy job's log to `python3 deploy/script/batch_timings.py` for its
structured phase records; container stability must not be interpreted as
application-level readiness.

Publish sample summary (job `created_at → started_at` includes matrix
waiting/runners; not isolated runner queue latency):

| Run | Scope/jobs | Push elapsed per image (s) | Job wait (s) | Pushed / already exists layer messages | Retries / HTTP 429, 5xx, timeout, reset |
|---|---|---:|---:|---:|---:|
| 52753912678/2 | full, 8 | 10.714–20.220 | 7–150 | 72 / 8 | 0 / 0 |
| 52936471438/1 | full, 8 | 7.069–10.248 | 6–116 | 72 / 8 | 0 / 0 |
| 52939389195/1 | incremental, 1 | 9.384 | 1 | 9 / 1 | 0 / 0 |

All 17 push jobs succeeded on the first attempt. Reproduce the counters
with `gh api --allow-escape-sequences repos/Muxi-X/MuXiFresh-Be-2.0/actions/jobs/JOB_ID/logs | python3 deploy/script/publish_timings.py`.
The parser never outputs raw log messages and reports uploaded bytes and
transport throughput unknown: per-layer `Pushed` is not bytes uploaded,
and `Layer already exists` contributes no measured upload traffic.
Docker documents [three concurrent layer downloads by default](https://docs.docker.com/reference/cli/docker/image/pull/#concurrent-downloads)
and [five uploads by default; push progress size is uncompressed](https://docs.docker.com/reference/cli/docker/image/push/#concurrent-uploads).
The production daemon process command line showed no concurrency overrides;
a separate daemon configuration override was not inspected. Allow for
internal layer concurrency in addition to worker/job limits.

The evidence does **not** identify current ACR aggregate congestion or
justify adaptive publishing: keep the proven matrix max-parallel 2 and
retry behavior. Full deployments have modest theoretical pre-pull
savings, especially compared with setup/recreate; incrementals have
none. The safety benefit is failure before changing any container and
verification of an immutable publish digest.

### Future approved WAN/cold benchmark

A production ACR/region cold-pull experiment is **not performed by this
PR**. Prefer a disposable non-production machine in the same region
first. If the maintainer later approves an actual host test, use a
separate ACR benchmark repository/namespace, never real release tags:
build equivalent-sized synthetic images with unique random layer content
for each trial, publish via dedicated scoped credentials, capture
manifest digests and compressed manifest layer sizes, record cache
outcomes, Docker disk free and daemon layer concurrency. Repeat
1/2/4-worker trials on the same runner/host conditions and capture
success, bytes from registry/network telemetry, wall time and 429/5xx/
timeout/retry signals. On the production host, obtain the same shared
deployment lock in a quiet maintenance window, verify disk/bandwidth
reserve, pull only these unique **benchmark digests** (no Compose up,
no `.env` changes), and remove only exact test refs after verifying no
container references their IDs. Never evict a production/shared image
just to manufacture a cold cache, never run global prune, and do not
change daemon knobs concurrently with benchmarking. Separate full and
incremental production observations, and consider an adaptive publish
worker pool with bounded retries/feedback only if repeatable WAN evidence
shows throughput improvement without worse failures.

Actual root installation, enabling the batch mode, real production
cold-pull comparison and any subsequent adaptive publishing decision
remain explicit maintainer operations.
