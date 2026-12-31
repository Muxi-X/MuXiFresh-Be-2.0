import fcntl
import hashlib
import json
import os
import signal
import subprocess
import sys
from pathlib import Path
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

import fresh_deploy_backend as backend


def digest(value):
    return "sha256:" + hashlib.sha256(value.encode()).hexdigest()


SHA = "a" * 40


def args(services, *, run=10, sha=SHA, workers=2):
    return ["batch", str(run), sha, str(workers), *[
        item for service in services
        for item in (service, digest(service + sha), "1000000")
    ]]


class FakeDocker:
    """Command-level simulator: real concurrent calls, no Docker daemon or network."""

    def __init__(self, directory):
        self.directory = directory
        self.images = {}
        self.containers = {}
        self.calls = []
        self.active_pulls = 0
        self.max_pulls = 0
        self.lock = threading.Lock()
        self.failed_pull = None
        self.failed_up = set()
        self.bad_health = set()
        self.mutate_tag_on_up = None
        self.fail_rm = False
        self.cancelled = False

    def ref(self, service, version):
        return f"registry.invalid/fresh/{service}:{version}"

    def env_version(self, service):
        key = backend.MAPPING[service][1] + "="
        return next((ln[len(key):] for ln in (self.directory / ".env").read_text().splitlines()
                     if ln.startswith(key)), "fallback")

    def seed(self, service, version):
        ref = self.ref(service, version)
        image = digest(service + version)
        self.images[ref] = image
        self.containers[service] = {
            "id": hashlib.sha256(service.encode()).hexdigest(),
            "image": image, "ref": ref, "health": "none",
        }

    def quiesce(self):
        assert self.active_pulls == 0

    def cancel(self):
        self.cancelled = True

    def run(self, *command, override=None, timeout=30, output=True):
        with self.lock:
            self.calls.append(command)
        if command[0] == "pull":
            with self.lock:
                self.active_pulls += 1
                self.max_pulls = max(self.max_pulls, self.active_pulls)
            try:
                time.sleep(0.03)
                service = command[1].split("/")[-1].split("@")[0].split(":")[0]
                if service == self.failed_pull:
                    raise backend.DeployError("synthetic pull error")
                self.images[command[1]] = digest(command[1])
                return ""
            finally:
                with self.lock:
                    self.active_pulls -= 1
        if command[:4] == ("compose", "config", "--format", "json"):
            service = next(s for s, (compose, _) in backend.MAPPING.items() if compose == command[-1])
            key = backend.MAPPING[service][1]
            return json.dumps({"services": {
                "unrelated": {"image": "dependency:old"},
                command[-1]: {"image": self.ref(service, override[key]),
                              "environment": {"SECRET": "do-not-record"}},
            }})
        if command[:3] == ("compose", "ps", "-aq"):
            service = next(s for s, (compose, _) in backend.MAPPING.items() if compose == command[-1])
            return self.containers.get(service, {}).get("id", "")
        if command[:2] == ("compose", "up"):
            assert "--pull" in command and command[command.index("--pull") + 1] == "never"
            assert "--no-deps" in command and "--no-build" in command
            assert self.active_pulls == 0
            service = next(s for s, (compose, _) in backend.MAPPING.items() if compose == command[-1])
            version = self.env_version(service)
            ref = self.ref(service, version)
            if self.mutate_tag_on_up == (service, version):
                self.images[ref] = digest("unexpected-out-of-band-image")
                self.mutate_tag_on_up = None
            image = self.images[ref]
            self.containers[service] = {
                "id": hashlib.sha256((service + version).encode()).hexdigest(),
                "image": image, "ref": ref,
                "health": "unhealthy" if (service, version) in self.bad_health else "none",
            }
            if (service, version) in self.failed_up:
                raise backend.DeployError("synthetic recreate error")
            return ""
        if command[:3] == ("compose", "rm", "-sf"):
            service = next(s for s, (compose, _) in backend.MAPPING.items() if compose == command[-1])
            self.containers.pop(service, None)
            return ""
        if command[:2] == ("image", "inspect"):
            ref = command[-1]
            if ref in self.images:
                return self.images[ref]
            if ref in self.images.values():
                return ref
            raise backend.DeployError("synthetic image missing")
        if command[:2] == ("image", "tag"):
            source, target = command[-2:]
            self.images[target] = self.images.get(source, source)
            return ""
        if command[:2] == ("image", "ls"):
            rows = []
            for ref, image in self.images.items():
                if "@" in ref:
                    repo, content = ref.rsplit("@", 1)
                    rows.append(f"{repo}|<none>|{content}|{image}")
                else:
                    repo, tag = ref.rsplit(":", 1)
                    rows.append(f"{repo}|{tag}|<none>|{image}")
            return "\n".join(rows)
        if command[:2] == ("image", "rm"):
            if self.fail_rm:
                raise backend.DeployError("synthetic cleanup failure")
            self.images.pop(command[-1], None)
            return ""
        if command[:2] == ("ps", "-aq"):
            return "\n".join(c["id"] for c in self.containers.values())
        if command[0] == "inspect":
            selected = [c for c in self.containers.values() if c["id"] in command[3:]]
            if command[2] == "{{.Image}}":
                return "\n".join(c["image"] for c in selected)
            c = selected[0]
            return f"running|false|0|{c['image']}|{c['health']}|{c['ref']}"
        raise AssertionError(f"unexpected command: {command}")


class DeployTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.env = self.directory / ".env"
        self.env.write_text("UNRELATED_SECRET=do-not-record\n" + "".join(
            f"{key}=old\n" for _, key in backend.MAPPING.values()
        ))
        self.env.chmod(0o600)
        self.docker = FakeDocker(self.directory)
        for service in backend.SERVICES:
            self.docker.seed(service, "old")
        self.old_env = self.env.read_bytes()
        self.emitter = patch("fresh_deploy_backend.emit").start()
        self.addCleanup(patch.stopall)

    def deploy(self, services, **kwargs):
        free = kwargs.pop("free_bytes", lambda: 20 * 1024**3)
        backend.entry(args(services, **kwargs), self.directory, self.docker,
                      sleep=lambda _: None, free_bytes=free)

    def calls(self, prefix):
        return [c for c in self.docker.calls if c[:len(prefix)] == prefix]

    def test_full_batch_pulls_bound_and_all_complete_before_serial_recreate(self):
        services = ("form", "gateway", "intro", "review")
        self.deploy(services, workers=2)
        self.assertEqual(self.docker.max_pulls, 2)
        calls = self.docker.calls
        last_pull = max(i for i, c in enumerate(calls) if c[0] == "pull")
        first_up = next(i for i, c in enumerate(calls) if c[:2] == ("compose", "up"))
        self.assertLess(last_pull, first_up)
        self.assertEqual([c[-1] for c in self.calls(("compose", "up"))], list(services))
        self.assertEqual(len(self.calls(("pull",))), len(services))
        self.assertEqual(self.docker.active_pulls, 0)
        self.assertFalse((self.directory / ".fresh-backend-journal.json").exists())
        for service in services:
            ref = self.docker.ref(service, SHA[:7])
            self.assertEqual(self.docker.containers[service]["image"], self.docker.images[ref])
            self.assertIn(f"muxifresh-backend-rollback/{service}:previous", self.docker.images)
        self.assertNotIn("prune", " ".join(" ".join(c) for c in calls))
        self.assertIn("UNRELATED_SECRET=do-not-record", self.env.read_text())

    def test_four_pull_workers(self):
        self.deploy(backend.SERVICES, workers=4)
        self.assertEqual(self.docker.max_pulls, 4)

    def test_failed_pre_pulls_never_change_versions_or_containers(self):
        self.docker.failed_pull = "gateway"
        before = {k: dict(v) for k, v in self.docker.containers.items()}
        with self.assertRaises(backend.DeployError):
            self.deploy(("form", "gateway", "intro"))
        self.assertEqual(self.env.read_bytes(), self.old_env)
        self.assertEqual(self.docker.containers, before)
        self.assertEqual(self.calls(("compose", "up")), [])
        self.assertFalse((self.directory / ".fresh-backend-journal.json").exists())

    def test_low_disk_before_or_after_pull(self):
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",), free_bytes=lambda: backend.MIN_FREE)
        self.assertFalse(self.calls(("pull",)))
        readings = iter([20 * 1024**3, 1])
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",), free_bytes=lambda: next(readings))
        self.assertEqual(self.env.read_bytes(), self.old_env)
        self.assertFalse(self.calls(("compose", "up")))

    def test_partial_failure_rolls_back_current_service_and_stops_later(self):
        self.docker.failed_up.add(("gateway", SHA[:7]))
        old_gateway = self.docker.containers["gateway"]["image"]
        with self.assertRaises(backend.DeployError):
            self.deploy(("form", "gateway", "intro"))
        self.assertEqual(self.docker.env_version("form"), SHA[:7])
        self.assertEqual(self.docker.env_version("gateway"), "old")
        self.assertEqual(self.docker.containers["gateway"]["image"], old_gateway)
        self.assertEqual(self.docker.env_version("intro"), "old")
        self.assertEqual([c[-1] for c in self.calls(("compose", "up"))], ["form", "gateway", "gateway"])
        self.assertFalse((self.directory / ".fresh-backend-journal.json").exists())
        self.assertEqual(len(self.calls(("pull",))), 3)
        self.docker.failed_up.clear()
        self.deploy(("form", "gateway", "intro"))  # Same run and SHA retry allowed.
        self.assertEqual(self.docker.env_version("gateway"), SHA[:7])

    def test_closed_event_pipe_never_interrupts_rollback(self):
        # Restore the original emit function (setUp mocks it for other tests).
        patch.stopall()
        self.docker.failed_up.add(("form", SHA[:7]))
        prior = self.docker.containers["form"]["image"]
        with patch("fresh_deploy_backend.os.write", side_effect=BrokenPipeError):
            with self.assertRaisesRegex(backend.DeployError, "synthetic recreate error"):
                self.deploy(("form",))
        self.assertEqual(self.docker.containers["form"]["image"], prior)
        self.assertEqual(self.docker.env_version("form"), "old")
        self.assertFalse((self.directory / ".fresh-backend-journal.json").exists())

    def test_resolve_rejects_invalid_model_without_leaking_raw_output(self):
        deployment = backend.Deployment(self.directory, self.docker)
        for response in ('secret-invalid-json', '{"services": {"form": null}}',
                         '{"services": {"form": {"image": 1}}}'):
            with self.subTest(response=response), patch.object(self.docker, "run", return_value=response):
                with self.assertRaisesRegex(backend.DeployError, "^invalid compose service image model$|^expected exactly one versioned service image$"):
                    deployment.resolve("form", "old")

    def test_recreate_correct_image_but_unhealthy_rolls_back(self):
        self.docker.bad_health.add(("form", SHA[:7]))
        previous = self.docker.containers["form"]["image"]
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",))
        self.assertEqual(self.docker.containers["form"]["image"], previous)
        self.assertEqual(self.docker.env_version("form"), "old")
        self.assertEqual(len(self.calls(("pull",))), 1)

    def test_wrong_actual_image_after_out_of_band_tag_change_rolls_back(self):
        self.docker.mutate_tag_on_up = ("form", SHA[:7])
        old_id = self.docker.containers["form"]["image"]
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",))
        self.assertEqual(self.docker.containers["form"]["image"], old_id)
        self.assertEqual(self.docker.env_version("form"), "old")
        self.assertEqual(len(self.calls(("pull",))), 1)

    def test_first_deploy_failure_preserves_absent_key_and_container(self):
        self.env.write_bytes(self.old_env.replace(b"FORM=old\n", b""))
        self.docker.containers.pop("form")
        before = self.env.read_bytes()
        self.docker.failed_up.add(("form", SHA[:7]))
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",))
        self.assertEqual(self.env.read_bytes(), before)
        self.assertNotIn("form", self.docker.containers)

    def test_interrupted_journal_restores_old_version_before_new_pulls(self):
        deployment = backend.Deployment(self.directory, self.docker, sleep=lambda _: None)
        old = deployment.snapshot("form")
        backend.save_state(deployment.journal_path, old)
        journal = deployment.journal_path.read_text()
        self.assertNotIn("UNRELATED_SECRET", journal)
        self.assertEqual(deployment.journal_path.stat().st_mode & 0o777, 0o600)
        latest = "c" * 7
        deployment.write_key("form", latest)
        self.docker.seed("form", latest)
        self.deploy(("form",), run=11)
        first_up = next(i for i, c in enumerate(self.docker.calls) if c[:2] == ("compose", "up"))
        first_pull = next(i for i, c in enumerate(self.docker.calls) if c[0] == "pull")
        self.assertLess(first_up, first_pull)
        self.assertFalse(deployment.journal_path.exists())

    def test_failed_rollback_keeps_journal_for_retry(self):
        self.docker.failed_up.update({("form", SHA[:7]), ("form", "old")})
        with self.assertRaises(backend.DeployError):
            self.deploy(("form",))
        journal = self.directory / ".fresh-backend-journal.json"
        self.assertTrue(journal.exists())
        self.docker.failed_up.clear()
        self.deploy(("form",))
        self.assertFalse(journal.exists())
        self.assertEqual(self.docker.env_version("form"), SHA[:7])

    def test_replay_and_legacy_after_batch_rejected_without_pull(self):
        self.deploy(("form",), run=11)
        previous_calls = len(self.calls(("pull",)))
        for invalid in (args(("form",), run=10), args(("form",), run=11, sha="c" * 40),
                        ["form", "older"]):
            with self.assertRaises(backend.DeployError):
                backend.entry(invalid, self.directory, self.docker,
                              sleep=lambda _: None, free_bytes=lambda: 20 * 1024**3)
        self.assertEqual(len(self.calls(("pull",))), previous_calls)

    def test_shared_lock_serializes_entire_batch_against_other_deploy(self):
        lock = self.directory / ".fresh-deploy.lock"
        fd = os.open(lock, os.O_CREAT | os.O_RDWR, 0o600)
        fcntl.flock(fd, fcntl.LOCK_EX)
        errors = []
        def worker():
            try:
                self.deploy(("form",))
            except Exception as exc:
                errors.append(exc)
        thread = threading.Thread(target=worker)
        thread.start()
        try:
            time.sleep(0.05)
            self.assertFalse(self.docker.calls)
        finally:
            os.close(fd)
            thread.join(timeout=5)
        self.assertFalse(thread.is_alive())
        self.assertFalse(errors)
        self.assertTrue(self.calls(("pull",)))

    def test_retention_only_removes_old_managed_refs(self):
        for n, sha in enumerate(("a" * 40, "b" * 40, "c" * 40), start=10):
            self.deploy(("form",), run=n, sha=sha)
        removed = {c[-1] for c in self.calls(("image", "rm"))}
        self.assertEqual(removed, {
            self.docker.ref("form", "a" * 7),
            self.docker.ref("form", "a" * 7).rsplit(":", 1)[0] + "@" + digest("form" + "a" * 40),
        })
        self.assertIn(self.docker.ref("form", "old"), self.docker.images)
        self.assertIn(self.docker.ref("form", "b" * 7), self.docker.images)
        self.assertIn(self.docker.ref("form", "c" * 7), self.docker.images)

    def test_cleanup_failure_keeps_durable_pending_refs_and_retries(self):
        for n, sha in enumerate(("a" * 40, "b" * 40), start=10):
            self.deploy(("form",), run=n, sha=sha)
        self.docker.fail_rm = True
        self.deploy(("form",), run=12, sha="c" * 40)
        state = self.directory / ".fresh-backend-retained.json"
        self.assertEqual(len(json.loads(state.read_text())["pending"]), 2)
        self.assertIn(self.docker.ref("form", "a" * 7), self.docker.images)
        self.docker.fail_rm = False
        self.deploy(("form",), run=13, sha="d" * 40)
        self.assertEqual(json.loads(state.read_text())["pending"], [])
        self.assertNotIn(self.docker.ref("form", "a" * 7), self.docker.images)

    def assert_interrupt_stops_pending_cleanup(self, stage):
        for n, sha in enumerate(("a" * 40, "b" * 40), start=10):
            self.deploy(("form",), run=n, sha=sha)
        self.docker.fail_rm = True
        self.deploy(("form",), run=12, sha="c" * 40)
        retention = self.directory / ".fresh-backend-retained.json"
        journal = self.directory / ".fresh-backend-journal.json"
        before_retention = retention.read_bytes()
        self.assertEqual(len(json.loads(before_retention)["pending"]), 2)
        self.assertFalse(journal.exists())
        before_env = self.env.read_bytes()
        before_containers = json.loads(json.dumps(self.docker.containers))
        before_images = self.docker.images.copy()
        original_run = self.docker.run
        lists = 0
        interrupted_at = None

        def interrupt(*command, **kwargs):
            nonlocal lists, interrupted_at
            if command[:2] == ("image", "ls"):
                lists += 1
            should_interrupt = (
                (stage == "list" and command[:2] == ("image", "ls"))
                or (stage == "remove" and command[:2] == ("image", "rm"))
                or (stage == "recheck" and lists == 2 and command[:2] == ("image", "inspect"))
            )
            if should_interrupt and interrupted_at is None:
                interrupted_at = len(self.docker.calls)
                backend.INTERRUPTS.handler(signal.SIGTERM, None)
            return original_run(*command, **kwargs)

        with patch.object(self.docker, "run", side_effect=interrupt):
            with self.assertRaises(backend.Interrupted):
                self.deploy(("form",), run=13, sha="d" * 40)
        self.assertIsNotNone(interrupted_at)
        self.assertEqual(len(self.docker.calls), interrupted_at)
        self.assertEqual(self.env.read_bytes(), before_env)
        self.assertEqual(self.docker.containers, before_containers)
        self.assertEqual(self.docker.images, before_images)
        self.assertEqual(retention.read_bytes(), before_retention)
        self.assertFalse(journal.exists())

    def test_interrupt_during_pending_cleanup_listing_stops_deployment(self):
        self.assert_interrupt_stops_pending_cleanup("list")

    def test_interrupt_during_pending_cleanup_removal_stops_deployment(self):
        self.assert_interrupt_stops_pending_cleanup("remove")

    def test_interrupt_during_pending_cleanup_recheck_stops_deployment(self):
        self.assert_interrupt_stops_pending_cleanup("recheck")

    def test_partial_batch_persists_pending_refs_until_next_run(self):
        for n, sha in enumerate(("a" * 40, "b" * 40), start=10):
            self.deploy(("form",), run=n, sha=sha)
        self.docker.failed_up.add(("gateway", "c" * 7))
        with self.assertRaises(backend.DeployError):
            self.deploy(("form", "gateway"), run=12, sha="c" * 40)
        state = self.directory / ".fresh-backend-retained.json"
        self.assertEqual(len(json.loads(state.read_text())["pending"]), 2)
        self.docker.failed_up.clear()
        self.deploy(("form", "gateway"), run=12, sha="c" * 40)
        self.assertEqual(json.loads(state.read_text())["pending"], [])

    def test_signal_during_popen_registration_terminates_real_child(self):
        executable = self.directory / "fake-docker"
        executable.write_text("#!/bin/sh\nsleep 30\n")
        executable.chmod(0o700)
        runner = backend.Docker(self.directory, executable=str(executable), home=self.directory)
        popen = subprocess.Popen
        children = []
        def signal_before_return(*a, **kw):
            child = popen(*a, **kw)
            children.append(child)
            os.kill(os.getpid(), signal.SIGTERM)
            return child
        original_handler = signal.signal(signal.SIGTERM, backend.INTERRUPTS.handler)
        try:
            with patch("fresh_deploy_backend.subprocess.Popen", side_effect=signal_before_return):
                with self.assertRaises(backend.Interrupted):
                    runner.run("pull", "fixture", timeout=10)
            self.assertEqual(len(children), 1)
            self.assertIsNotNone(children[0].poll())
            self.assertFalse(runner.active)
        finally:
            signal.signal(signal.SIGTERM, original_handler)
            for child in children:
                if child.poll() is None:
                    child.kill()
                    child.wait()

    def test_idempotent_retry_preserves_previous_alias(self):
        self.deploy(("form",))
        alias = "muxifresh-backend-rollback/form:previous"
        previous = self.docker.images[alias]
        self.deploy(("form",))
        self.assertEqual(self.docker.images[alias], previous)

    def test_kill9_parent_does_not_release_lock_until_surviving_child_exits(self):
        # The child holds the exact inherited open file description, not a
        # separately acquired lock. Kill only our own synthetic parent.
        marker = self.directory / "child-started"
        executable = self.directory / "fake-docker"
        executable.write_text(f'#!/bin/sh\ntouch "{marker}"\nsleep 1\n')
        executable.chmod(0o700)
        script = """
from pathlib import Path
import sys
import fresh_deploy_backend as backend
directory, executable = Path(sys.argv[1]), sys.argv[2]
docker = backend.Docker(directory, executable=executable, home=directory)
with backend.Deployment(directory, docker).locked():
    docker.run("compose", "up", timeout=10)
"""
        proc = subprocess.Popen([sys.executable, "-c", script, str(self.directory), str(executable)],
                                cwd=Path(backend.__file__).parent,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 3
            while not marker.exists() and time.monotonic() < deadline:
                time.sleep(0.01)
            self.assertTrue(marker.exists())
            proc.kill()
            proc.wait(timeout=3)
            fd = os.open(self.directory / ".fresh-deploy.lock", os.O_RDWR)
            try:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                deadline = time.monotonic() + 3
                while time.monotonic() < deadline:
                    try:
                        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        break
                    except BlockingIOError:
                        time.sleep(0.05)
                else:
                    self.fail("lock still held after synthetic Docker child exited")
            finally:
                os.close(fd)
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()

    def test_real_subprocess_timeout_is_bounded(self):
        executable = self.directory / "fake-docker"
        executable.write_text("#!/bin/sh\nsleep 30\n")
        executable.chmod(0o700)
        runner = backend.Docker(self.directory, executable=str(executable), home=self.directory)
        start = time.monotonic()
        with self.assertRaises(backend.DeployError):
            runner.run("pull", "fixture", timeout=0.1)
        self.assertLess(time.monotonic() - start, 6)
        self.assertFalse(runner.active)

    def test_invalid_arguments(self):
        for request in (
            ["shell", "a"], args(("form", "form")), args(("gateway", "form")),
            args(("form",), workers=8), args(("form",), run=0),
            ["batch", "1", SHA, "2", "form", "bad", "1"],
        ):
            with self.assertRaises(backend.DeployError):
                backend.parse_request(request)


if __name__ == "__main__":
    unittest.main()
