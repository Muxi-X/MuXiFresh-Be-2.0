#!/usr/bin/python3 -I
"""Root-installed backend deployment entry point. Never run from an untrusted checkout."""

from concurrent.futures import ThreadPoolExecutor, as_completed
from contextlib import contextmanager
from dataclasses import dataclass
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time

# Do not allow a remote SSH caller to override these paths via environment or arguments.
DEPLOY_DIR = Path("/root/fresh-dp")
DOCKER = "/usr/bin/docker"
MAPPING = {
    "form": ("form", "FORM"),
    "gateway": ("gateway", "GATEWAY"),
    "intro": ("intro", "INTRO"),
    "review": ("review", "REVIEW"),
    "schedule": ("schedule", "SCHEDULE"),
    "task": ("task", "TASK"),
    "user": ("user", "USER_VERSION"),
    "userauth": ("auth", "USERAUTH"),
}
SERVICES = tuple(MAPPING)
DIGEST = re.compile(r"sha256:[0-9a-f]{64}\Z")
FULL_SHA = re.compile(r"[0-9a-f]{40}\Z")
VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")
REF = re.compile(r"[A-Za-z0-9][A-Za-z0-9._:/-]{1,500}\Z")
MIN_FREE = 4 * 1024**3
MAX_IMAGE_SIZE = 20 * 1024**3
PULL_TIMEOUT = 600
UP_TIMEOUT = 120
OUT_LOCK = threading.Lock()


class DeployError(Exception):
    pass


class Interrupted(DeployError):
    pass


class InterruptGate:
    """Defer main-thread signal exceptions only across child lifetime bookkeeping."""

    def __init__(self):
        self.depth = 0
        self.pending = False

    def handler(self, _sig, _frame):
        if self.depth:
            self.pending = True
            return
        self.pending = False
        raise Interrupted("interrupted")

    @contextmanager
    def defer(self):
        # Python runs signal handlers only in the main thread. Worker spawn
        # and cancellation are serialized by Docker.lock.
        main = threading.current_thread() is threading.main_thread()
        if main:
            self.depth += 1
        try:
            yield
        finally:
            if main:
                self.depth -= 1
                if not self.depth and self.pending:
                    self.pending = False
                    raise Interrupted("interrupted")


INTERRUPTS = InterruptGate()


def emit(**fields):
    """Controlled JSON only: never print .env, registry credentials, or command output."""
    # Telemetry is best-effort: a closed SSH/logging pipe must not interrupt
    # a recreate, rollback, or journal recovery. Avoid buffering on stdout.
    with OUT_LOCK:
        try:
            line = "FRESH_BACKEND_EVENT " + json.dumps(fields, separators=(",", ":")) + "\n"
            os.write(sys.stdout.fileno(), line.encode())
        except OSError:
            pass


@contextmanager
def phase(service, name):
    start = time.monotonic()
    emit(service=service, phase=name, event="start")
    try:
        yield
    except BaseException:
        emit(service=service, phase=name, event="end", status="failed",
             elapsed_ms=round((time.monotonic() - start) * 1000))
        raise
    else:
        emit(service=service, phase=name, event="end", status="ok",
             elapsed_ms=round((time.monotonic() - start) * 1000))


@dataclass(frozen=True)
class Target:
    service: str
    digest: str | None
    size: int


@dataclass(frozen=True)
class Request:
    version: str
    targets: tuple[Target, ...]
    workers: int
    run: int | None = None
    sha: str | None = None


def parse_request(argv):
    # Legacy single-service mode, only until an administrator enables the first batch.
    if len(argv) == 2 and argv[0] in MAPPING and VERSION.fullmatch(argv[1]):
        return Request(argv[1], (Target(argv[0], None, 0),), 1)
    if len(argv) < 7 or argv[0] != "batch" or (len(argv) - 4) % 3 or len(argv) > 4 + 3 * len(SERVICES):
        raise DeployError("invalid arguments")
    _, number, sha, workers, *entries = argv
    if (not re.fullmatch(r"[1-9][0-9]{0,17}", number)
            or not FULL_SHA.fullmatch(sha) or workers not in ("1", "2", "4")):
        raise DeployError("invalid batch revision or worker count")
    targets = []
    for service, digest, size in zip(entries[::3], entries[1::3], entries[2::3]):
        if (service not in MAPPING or not DIGEST.fullmatch(digest)
                or not re.fullmatch(r"[1-9][0-9]{0,11}", size)
                or int(size) > MAX_IMAGE_SIZE):
            raise DeployError("invalid service artifact")
        targets.append(Target(service, digest, int(size)))
    selected = tuple(t.service for t in targets)
    if tuple(s for s in SERVICES if s in selected) != selected:
        raise DeployError("duplicate or out-of-order service")
    return Request(sha[:7], tuple(targets), int(workers), int(number), sha)


class Docker:
    def __init__(self, directory, executable=DOCKER, home="/root"):
        self.directory = directory
        self.home = home
        self.executable = executable
        self.active = set()
        self.lock = threading.Lock()
        self.cancelled = threading.Event()
        self.lock_fd = None

    @staticmethod
    def terminate(proc):
        try:
            os.killpg(proc.pid, signal.SIGTERM)
            proc.wait(timeout=5)
        except ProcessLookupError:
            pass
        except subprocess.TimeoutExpired:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait()

    def quiesce(self):
        with INTERRUPTS.defer():
            with self.lock:
                active = tuple(self.active)
            for proc in active:
                if proc.poll() is None:
                    self.terminate(proc)

    def cancel(self):
        with INTERRUPTS.defer():
            self.cancelled.set()
            self.quiesce()

    def run(self, *args, override=None, timeout=30, output=True):
        # Sudo environment and caller Docker/Compose settings cannot select another daemon/project.
        env = {"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
               "HOME": str(self.home), "LC_ALL": "C.UTF-8",
               "DOCKER_HOST": "unix:///var/run/docker.sock"}
        env.update(override or {})
        proc = None
        try:
            # No asynchronous Interrupted exception between child creation
            # and registration; the outer cleanup is established first.
            with INTERRUPTS.defer():
                with self.lock:
                    if self.cancelled.is_set():
                        raise Interrupted("cancelled")
                    proc = subprocess.Popen([self.executable, *args], cwd=self.directory, env=env,
                                            stdout=subprocess.PIPE if output else subprocess.DEVNULL,
                                            stderr=subprocess.DEVNULL, start_new_session=True,
                                            # The same flock survives even if the root script dies.
                                            pass_fds=() if self.lock_fd is None else (self.lock_fd,))
                    self.active.add(proc)
            data, _ = proc.communicate(timeout=timeout)
            if proc.returncode:
                raise DeployError(f"docker {args[0]} failed (exit {proc.returncode})")
            return data.decode().strip() if data is not None else ""
        except subprocess.TimeoutExpired:
            with INTERRUPTS.defer():
                self.terminate(proc)
            raise DeployError(f"docker {args[0]} timed out") from None
        except BaseException:
            if proc is not None and proc.poll() is None:
                with INTERRUPTS.defer():
                    self.terminate(proc)
            raise
        finally:
            if proc is not None:
                with INTERRUPTS.defer():
                    if proc.poll() is None:
                        self.terminate(proc)
                    if proc.stdout is not None:
                        proc.stdout.close()
                    with self.lock:
                        self.active.discard(proc)


def atomic_write(path, data, mode=0o600):
    fd, temporary = tempfile.mkstemp(prefix=".fresh-backend-", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as out:
            os.fchmod(out.fileno(), mode)
            out.write(data)
            out.flush()
            os.fsync(out.fileno())
        os.replace(temporary, path)
        fsync_directory(path.parent)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def fsync_directory(directory):
    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def checked_file(path, *, missing=False):
    try:
        info = path.lstat()
    except FileNotFoundError:
        if missing:
            return None
        raise DeployError("required deployment file missing") from None
    if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid()
            or stat.S_IMODE(info.st_mode) & 0o022):
        raise DeployError("unsafe deployment file ownership or permissions")
    return info


def load_state(path, default):
    info = checked_file(path, missing=True)
    if info is None:
        return default
    if stat.S_IMODE(info.st_mode) != 0o600:
        raise DeployError("deployment state must be private")
    try:
        return json.loads(path.read_bytes())
    except (OSError, ValueError):
        raise DeployError("invalid deployment state") from None


def save_state(path, value):
    checked_file(path, missing=True)
    atomic_write(path, json.dumps(value, separators=(",", ":")).encode() + b"\n")


def remove_state(path):
    path.unlink()
    fsync_directory(path.parent)


class Deployment:
    def __init__(self, directory, docker, *, sleep=time.sleep, free_bytes=None,
                 rollback_namespace="muxifresh-backend-rollback"):
        self.directory = directory
        self.rollback_namespace = rollback_namespace
        self.docker = docker
        self.sleep = sleep
        self.free_bytes = free_bytes or self.docker_free
        self.env = directory / ".env"
        self.lock_path = directory / ".fresh-deploy.lock"
        self.journal_path = directory / ".fresh-backend-journal.json"
        self.epoch_path = directory / ".fresh-backend-epoch.json"
        self.retention_path = directory / ".fresh-backend-retained.json"

    @contextmanager
    def locked(self):
        info = self.directory.lstat()
        if (not stat.S_ISDIR(info.st_mode) or info.st_uid != os.geteuid()
                or stat.S_IMODE(info.st_mode) & 0o022):
            raise DeployError("unsafe deployment directory")
        fd = os.open(self.lock_path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
        try:
            lock_info = os.fstat(fd)
            if (not stat.S_ISREG(lock_info.st_mode) or lock_info.st_uid != os.geteuid()
                    or stat.S_IMODE(lock_info.st_mode) & 0o022):
                raise DeployError("unsafe deployment lock")
            fcntl.flock(fd, fcntl.LOCK_EX)
            prior_fd = getattr(self.docker, "lock_fd", None)
            self.docker.lock_fd = fd
            try:
                yield
            finally:
                self.docker.lock_fd = prior_fd
        finally:
            # Never LOCK_UN: a surviving Docker child must retain the shared lock
            # via the same open file description until its own exit.
            os.close(fd)

    def compose(self, *args, **kwargs):
        return self.docker.run("compose", *args, **kwargs)

    def docker_free(self):
        directory = self.docker.run("info", "--format", "{{.DockerRootDir}}")
        if not directory.startswith("/"):
            raise DeployError("invalid Docker data root")
        # Engine 29 can store layers/snapshots under containerd as well.
        # Production uses the standard path; check both mounts independently.
        paths = [Path(directory)]
        if Path("/var/lib/containerd").is_dir():
            paths.append(Path("/var/lib/containerd"))
        return min(shutil.disk_usage(path).free for path in paths)

    def ensure_space(self, size=0):
        # Published image.Size is uncompressed; reserve another copy for extraction
        # and compressed layers. This is conservative estimation, not a quota.
        if self.free_bytes() < MIN_FREE + 2 * size:
            raise DeployError("insufficient Docker disk reserve")

    def admit(self, req):
        prior = load_state(self.epoch_path, None)
        if prior is not None:
            if (not isinstance(prior, dict) or type(prior.get("run")) is not int
                    or prior["run"] < 1 or not isinstance(prior.get("sha"), str)
                    or not FULL_SHA.fullmatch(prior["sha"])):
                raise DeployError("invalid revision guard")
            if req.run is None:
                raise DeployError("batch mode initialized; legacy arguments disabled")
            if req.run < prior["run"] or (req.run == prior["run"] and req.sha != prior["sha"]):
                raise DeployError("stale or conflicting revision")
        if req.run is not None:
            save_state(self.epoch_path, {"run": req.run, "sha": req.sha})

    def read_key(self, service):
        _, key = MAPPING[service]
        checked_file(self.env)
        prefix = key.encode() + b"="
        values = [line[len(prefix):].rstrip(b"\r\n")
                  for line in self.env.read_bytes().splitlines(keepends=True)
                  if line.startswith(prefix)]
        if len(values) > 1:
            raise DeployError("duplicate version key")
        if not values:
            return None
        try:
            value = values[0].decode("ascii")
        except UnicodeError:
            raise DeployError("invalid existing version") from None
        if value and not VERSION.fullmatch(value):
            raise DeployError("invalid existing version")
        return value

    def write_key(self, service, value):
        _, key = MAPPING[service]
        if value is not None and value and not VERSION.fullmatch(value):
            raise DeployError("invalid version")
        info = checked_file(self.env)
        prefix = key.encode() + b"="
        lines = self.env.read_bytes().splitlines(keepends=True)
        indexes = [i for i, line in enumerate(lines) if line.startswith(prefix)]
        if len(indexes) > 1:
            raise DeployError("duplicate version key")
        if indexes:
            i = indexes[0]
            if value is None:
                del lines[i]
            else:
                ending = lines[i][len(lines[i].rstrip(b"\r\n")):]
                lines[i] = prefix + value.encode() + ending
        elif value is not None:
            lines.insert(0, prefix + value.encode() + b"\n")
        atomic_write(self.env, b"".join(lines), stat.S_IMODE(info.st_mode))

    def resolve(self, service, version):
        compose, key = MAPPING[service]
        # Compose includes transitive depends_on services even with a service
        # selector. The full model may contain secret values: inspect it only
        # in memory, and never expose its raw output or parsing exceptions.
        try:
            model = json.loads(self.compose("config", "--format", "json", compose, override={key: version}))
            ref = model["services"][compose]["image"]
        except (ValueError, KeyError, TypeError):
            raise DeployError("invalid compose service image model") from None
        if not isinstance(ref, str) or not REF.fullmatch(ref) or not ref.endswith(":" + version):
            raise DeployError("expected exactly one versioned service image")
        return ref

    def image_id(self, ref):
        result = self.docker.run("image", "inspect", "--format", "{{.Id}}", ref)
        if not DIGEST.fullmatch(result):
            raise DeployError("invalid local image ID")
        return result

    def container(self, service):
        compose, _ = MAPPING[service]
        IDs = self.compose("ps", "-aq", compose).splitlines()
        if not IDs:
            return None
        if len(IDs) != 1 or not re.fullmatch(r"[0-9a-f]{12,64}", IDs[0]):
            raise DeployError("unexpected service container count")
        form = "{{.State.Status}}|{{.State.Restarting}}|{{.RestartCount}}|{{.Image}}|{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}|{{.Config.Image}}"
        values = self.docker.run("inspect", "--format", form, IDs[0]).split("|")
        if len(values) != 6 or not DIGEST.fullmatch(values[3]):
            raise DeployError("invalid container snapshot")
        return (IDs[0], *values)

    def can_stabilize(self, snapshot, expect):
        return (snapshot is not None and snapshot[1:3] == ("running", "false")
                and snapshot[4] == expect and snapshot[5] in ("none", "healthy"))

    def stable(self, service, expect):
        for _ in range(10):
            before = self.container(service)
            if self.can_stabilize(before, expect):
                self.sleep(3)
                after = self.container(service)
                if before == after:
                    return
            self.sleep(1)
        raise DeployError("container did not stabilize on expected image")

    def snapshot(self, service):
        old = self.read_key(service)
        previous = self.container(service)
        old_id = None if previous is None else previous[4]
        if old_id is not None:
            if not old or previous[6] != self.resolve(service, old):
                raise DeployError("existing container/version drift; reconcile manually")
            if self.image_id(old_id) != old_id:
                raise DeployError("rollback image unavailable")
        return {"service": service, "old_version": old, "old_id": old_id}

    def validated_journal(self):
        journal = load_state(self.journal_path, None)
        if journal is None:
            return None
        if (not isinstance(journal, dict) or set(journal) != {"service", "old_version", "old_id"}
                or not isinstance(journal["service"], str) or journal["service"] not in MAPPING):
            raise DeployError("invalid rollback journal")
        old = journal["old_version"]
        old_id = journal["old_id"]
        if ((old is not None and (not isinstance(old, str) or (old and not VERSION.fullmatch(old))))
                or (old_id is not None and (not isinstance(old_id, str) or not DIGEST.fullmatch(old_id) or not old))):
            raise DeployError("invalid rollback journal values")
        return journal

    def rollback(self, *, recovering=False):
        journal = self.validated_journal()
        if journal is None:
            return
        service = journal["service"]
        old = journal["old_version"]
        old_id = journal["old_id"]
        compose, _ = MAPPING[service]
        with phase(service, "recovery_rollback" if recovering else "rollback"):
            if old_id is not None:
                old_ref = self.resolve(service, old)
                if self.image_id(old_id) != old_id:
                    raise DeployError("rollback image missing")
                self.docker.run("image", "tag", old_id, old_ref, output=False)
                if self.image_id(old_ref) != old_id:
                    raise DeployError("rollback tag changed")
            self.write_key(service, old)
            if old_id is None:
                # Preserve absence if the service had no container before deployment.
                self.compose("rm", "-sf", compose, timeout=UP_TIMEOUT, output=False)
                if self.container(service) is not None:
                    raise DeployError("failed to remove new container")
            else:
                self.compose("up", "-d", "--no-deps", "--no-build", "--pull", "never", compose,
                             timeout=UP_TIMEOUT, output=False)
                self.stable(service, old_id)
            if self.read_key(service) != old:
                raise DeployError("rollback version key changed")
            remove_state(self.journal_path)

    def pull(self, target, version):
        ref = self.resolve(target.service, version)
        digest_ref = ref.rsplit(":", 1)[0] + "@" + target.digest if target.digest else None
        with phase(target.service, "pull"):
            self.docker.run("pull", digest_ref or ref, timeout=PULL_TIMEOUT, output=False)
            # Inspect the exact registry manifest reference, never pull it again.
            image = self.image_id(digest_ref or ref)
        return {"tag": ref, "digest": digest_ref, "id": image}

    def prepull(self, req):
        pool = ThreadPoolExecutor(max_workers=min(req.workers, len(req.targets)))
        futures = {}
        try:
            for target in req.targets:
                futures[pool.submit(self.pull, target, req.version)] = target.service
            results = {}
            for future in as_completed(futures):
                results[futures[future]] = future.result()
            return results
        except BaseException:
            for future in futures:
                future.cancel()
            self.docker.cancel()
            raise
        finally:
            with INTERRUPTS.defer():
                pool.shutdown(wait=True, cancel_futures=True)

    def deploy_one(self, target, req, image, old):
        service = target.service
        compose, _ = MAPPING[service]
        # Full batch pre-pull succeeded. Check immutable digest before local tagging.
        if self.image_id(image["digest"] or image["tag"]) != image["id"]:
            raise DeployError("pre-pulled image ref changed")
        # Revalidate snapshot before modifying any version key or tag.
        if self.snapshot(service) != old:
            raise DeployError("service changed during pre-pull")
        if old["old_id"] is not None and old["old_id"] != image["id"]:
            # Pin a displaced ID, but an idempotent retry must not replace the previous alias.
            retain = f"{self.rollback_namespace}/{service}:previous"
            self.docker.run("image", "tag", old["old_id"], retain, output=False)
        save_state(self.journal_path, old)
        try:
            if image["digest"]:
                self.docker.run("image", "tag", image["id"], image["tag"], output=False)
            if self.image_id(image["tag"]) != image["id"]:
                raise DeployError("target tag changed")
            self.write_key(service, req.version)
            if self.image_id(image["tag"]) != image["id"]:
                raise DeployError("target tag changed before recreate")
            with phase(service, "recreate"):
                self.compose("up", "-d", "--no-deps", "--no-build", "--pull", "never", compose,
                             timeout=UP_TIMEOUT, output=False)
            with phase(service, "container_stable"):
                self.stable(service, image["id"])
            if self.read_key(service) != req.version:
                raise DeployError("deployed version key changed")
            remove_state(self.journal_path)  # Commit only after correct actual image and stability.
        except BaseException:
            # No surviving registered Docker CLI from this attempt may race rollback.
            self.docker.quiesce()
            self.rollback()  # A failure leaves this per-service journal for recovery.
            raise
        emit(service=service, event="deployed")

    def valid_managed_ref(self, service, ref):
        if not isinstance(ref, str):
            return False
        if "@" in ref:
            repository, digest = ref.rsplit("@", 1)
            return bool(DIGEST.fullmatch(digest)
                        and self.resolve(service, "0000000").rsplit(":", 1)[0] == repository)
        version = ref.rsplit(":", 1)[-1]
        return bool(REF.fullmatch(ref) and VERSION.fullmatch(version)
                    and self.resolve(service, version) == ref)

    def retained(self):
        state = load_state(self.retention_path, {"services": {}, "pending": []})
        if (not isinstance(state, dict) or set(state) != {"services", "pending"}
                or not isinstance(state["services"], dict) or not isinstance(state["pending"], list)):
            raise DeployError("invalid retention metadata")
        for service, records in state["services"].items():
            if service not in MAPPING or not isinstance(records, list) or len(records) > 2:
                raise DeployError("invalid retention metadata")
            for record in records:
                if (not isinstance(record, dict) or set(record) != {"tag", "digest", "id"}
                        or not self.valid_managed_ref(service, record["tag"]) or "@" in record["tag"]
                        or not isinstance(record["id"], str) or not DIGEST.fullmatch(record["id"])
                        or (record["digest"] is not None and (
                            not self.valid_managed_ref(service, record["digest"]) or "@" not in record["digest"]
                        ))):
                    raise DeployError("invalid retention record")
        for item in state["pending"]:
            if (not isinstance(item, dict) or set(item) != {"service", "ref", "id"}
                    or not isinstance(item["service"], str) or item["service"] not in MAPPING
                    or not isinstance(item["id"], str) or not DIGEST.fullmatch(item["id"])
                    or not self.valid_managed_ref(item["service"], item["ref"])):
                raise DeployError("invalid pending cleanup record")
        return state

    def update_retention(self, state, service, image, old):
        records = state["services"].get(service, [])
        # Only manage tags this script created from authenticated publish digests.
        previous = next((r for r in records
                         if old["old_id"] == r["id"] and r != image), None)
        if records and records[0] == image and len(records) == 2:
            previous = records[1]  # Idempotent retry keeps its previous release.
        kept = [image] + ([previous] if previous is not None else [])
        state["services"][service] = kept
        for record in records:
            if record not in kept:
                for ref in (record["tag"], record["digest"]):
                    item = {"service": service, "ref": ref, "id": record["id"]}
                    if ref and item not in state["pending"]:
                        state["pending"].append(item)
        # Obsolete records remain durable until cleanup confirms the ref is gone.
        save_state(self.retention_path, state)

    def local_refs(self):
        rows = self.docker.run("image", "ls", "--digests", "--no-trunc",
                              "--format", "{{.Repository}}|{{.Tag}}|{{.Digest}}|{{.ID}}")
        result = {}
        for row in rows.splitlines():
            fields = row.split("|")
            if len(fields) != 4 or not DIGEST.fullmatch(fields[3]):
                raise DeployError("cannot safely inspect local image refs")
            repo, tag, digest, image_id = fields
            if repo == "<none>":
                continue
            for ref in (repo + ":" + tag if tag != "<none>" else None,
                        repo + "@" + digest if DIGEST.fullmatch(digest) else None):
                if ref is not None:
                    if ref in result and result[ref] != image_id:
                        raise DeployError("ambiguous local image ref")
                    result[ref] = image_id
        return result

    def cleanup(self, state):
        if not state["pending"]:
            return
        retained_refs = {ref for records in state["services"].values() for image in records
                         for ref in (image["tag"], image["digest"]) if ref}
        retained_ids = {image["id"] for records in state["services"].values() for image in records}
        try:
            self.local_refs()  # Fail closed if daemon image listing is unavailable.
            containers = self.docker.run("ps", "-aq").splitlines()
            if not all(re.fullmatch(r"[0-9a-f]{12,64}", cid) for cid in containers):
                return
            used_ids = set(self.docker.run("inspect", "--format", "{{.Image}}", *containers).splitlines()) if containers else set()
            if not all(DIGEST.fullmatch(image) for image in used_ids):
                return
            for item in state["pending"]:
                ref, image_id = item["ref"], item["id"]
                if (ref not in retained_refs
                        and image_id not in retained_ids and image_id not in used_ids):
                    try:
                        if self.image_id(ref) == image_id:
                            self.docker.run("image", "rm", ref, output=False)  # no force/global prune
                    except Interrupted:
                        raise
                    except DeployError:
                        emit(event="cleanup_skipped")
            # Re-list; only forget refs proven absent, taken over by a retained
            # release, or changed to another ID by an out-of-band owner.
            existing = self.local_refs()
        except Interrupted:
            raise
        except DeployError:
            emit(event="cleanup_skipped")
            return
        pending = []
        for item in state["pending"]:
            ref = item["ref"]
            if ref in retained_refs:
                continue
            try:
                if self.image_id(ref) == item["id"]:
                    pending.append(item)
            except Interrupted:
                raise
            except DeployError:
                # A failed inspect alone could be a transient daemon error.
                # Keep the entry if the independent successful listing still has it.
                if ref in existing:
                    pending.append(item)
        state["pending"] = pending
        save_state(self.retention_path, state)

    def run(self, req):
        if req.run is None:
            return self.run_locked(req)
        with phase("batch", "deployment"):
            return self.run_locked(req)

    def run_locked(self, req):
        with self.locked():
            checked_file(self.env)
            if (self.directory / ".env.backend-bak").exists():
                raise DeployError("legacy rollback backup exists; reconcile before migration")
            # A previous interrupted batch may have changed .env or a container.
            # Recover before checking a legitimate replay's immutable release artifacts.
            self.admit(req)
            self.rollback(recovering=True)
            data = self.retained()
            self.cleanup(data)  # Retry prior pending cleanup before checking disk reserve.
            self.ensure_space(sum(target.size for target in req.targets))
            olds = {target.service: self.snapshot(target.service) for target in req.targets}
            if req.run is None:
                images = self.prepull(req)
            else:
                with phase("batch", "prepull"):
                    images = self.prepull(req)
            self.ensure_space()
            # Recheck every selected image before any service mutation.
            for image in images.values():
                if self.image_id(image["digest"] or image["tag"]) != image["id"]:
                    raise DeployError("pre-pulled image reference changed")
            for target in req.targets:
                image = images[target.service]
                old = olds[target.service]
                self.deploy_one(target, req, image, old)
                if target.digest:
                    self.update_retention(data, target.service, image, old)
            # No cleanup between pulls and recreates: future images may still be in use by the batch.
            self.cleanup(data)


def entry(argv, directory=DEPLOY_DIR, docker=None, **kwargs):
    request = parse_request(argv)
    deployment = Deployment(directory, docker or Docker(directory), **kwargs)
    deployment.run(request)


def main():
    if os.geteuid() != 0:
        print("root installation required", file=sys.stderr)
        return 2
    os.umask(0o077)

    for sig in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(sig, INTERRUPTS.handler)
    try:
        entry(sys.argv[1:])
        return 0
    except DeployError as exc:
        # DeployError messages are controlled, never arbitrary command output.
        emit(event="deployment_failed", reason=str(exc))
        return 1
    except (OSError, ValueError):
        emit(event="deployment_failed", reason="local deployment state or I/O error")
        return 1


if __name__ == "__main__":
    sys.exit(main())
