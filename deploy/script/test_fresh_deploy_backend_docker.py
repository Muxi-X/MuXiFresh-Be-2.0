"""Explicit local Docker integration; default CI does not use a Docker daemon."""

import io
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import time
import unittest
import urllib.request
import uuid

import fresh_deploy_backend as backend
from registry_benchmark import cleanup_local, docker


class LocalCleanupTests(unittest.TestCase):
    def test_timeout_does_not_abort_remaining_cleanup(self):
        commands = [("compose", "down"), ("image", "rm", "fixture"), ("rm", "-f", "fixture-registry")]
        calls = []

        def fake(*args, check):
            self.assertFalse(check)
            calls.append(args)
            if len(calls) <= 2:
                raise subprocess.TimeoutExpired(args, 1)

        with self.assertRaisesRegex(RuntimeError, "local fixture cleanup incomplete"):
            cleanup_local(commands, run=fake)
        self.assertEqual(calls, commands)

    def test_cleanup_timeout_does_not_mask_primary_failure(self):
        def fake(*args, check):
            raise subprocess.TimeoutExpired(args, 1)

        with self.assertRaisesRegex(ValueError, "primary failure"):
            try:
                raise ValueError("primary failure")
            finally:
                cleanup_local([("rm", "-f", "fixture-registry")], run=fake)


@unittest.skipUnless(os.environ.get("FRESH_BACKEND_TEST_DOCKER") == "1",
                     "opt-in local Docker integration requires existing registry:2 and Go")
class RealDockerTests(unittest.TestCase):
    def test_digest_batch_and_unready_container_rollback(self):
        # Use the same PATH-resolved Docker CLI for fixture setup and the local adapter.
        # The production root-installed adapter remains pinned to /usr/bin/docker.
        executable = shutil.which("docker")
        if executable is None:
            self.skipTest("Docker CLI not found on PATH")
        executable = os.path.abspath(executable)
        # No external base image or module download: build a static synthetic sleep/exit binary.
        docker("image", "inspect", "registry:2")
        name = "fresh111-it-" + uuid.uuid4().hex[:12]
        with tempfile.TemporaryDirectory(prefix=name) as temporary:
            directory = Path(temporary)
            code = directory / "main.go"
            binary = directory / "fixture"
            code.write_text('package main\nimport ("os"; "time")\n'
                            'func main() { if len(os.Args)>1 { os.Exit(7) }; time.Sleep(24*time.Hour) }\n')
            subprocess.run(["go", "build", "-o", str(binary), str(code)], cwd=directory,
                           env={**os.environ, "CGO_ENABLED": "0", "GOTOOLCHAIN": "local"},
                           check=True, timeout=120, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            blob = binary.read_bytes()
            stream = io.BytesIO()
            item = tarfile.TarInfo("fixture")
            item.mode = 0o755
            item.size = len(blob)
            with tarfile.open(fileobj=stream, mode="w") as archive:
                archive.addfile(item, io.BytesIO(blob))
            rootfs = stream.getvalue()

            refs = {f"{name}-rollback/{service}:previous" for service in ("form", "userauth")}
            compose_args = ("compose", "--project-directory", str(directory),
                            "-f", str(directory / "compose.yaml"))
            try:
                docker("run", "--pull", "never", "--rm", "-d", "--name", name,
                       "-p", "127.0.0.1::5000", "registry:2")
                binding = docker("port", name, "5000/tcp")[0]
                self.assertRegex(binding, r"^127\.0\.0\.1:[0-9]+$")
                for _ in range(30):
                    try:
                        with urllib.request.urlopen(f"http://{binding}/v2/", timeout=1):
                            break
                    except OSError:
                        time.sleep(0.2)
                else:
                    self.fail("loopback registry unavailable")
                repository = f"{binding}/{name}"
                (directory / "compose.yaml").write_text(
                    f"name: {name}\nservices:\n"
                    f"  form:\n    image: {repository}/form:${{FORM}}\n    depends_on: [auth]\n"
                    f"  auth:\n    image: {repository}/auth:${{USERAUTH}}\n"
                )
                env = directory / ".env"
                env.write_text("FORM=old\nUSERAUTH=old\nUNRELATED_SECRET=fixture\n")
                env.chmod(0o600)

                def make(service, version, *, fail=False, publish=False):
                    ref = f"{repository}/{service}:{version}"
                    refs.add(ref)
                    cmd = 'CMD ["/fixture","fail"]' if fail else 'CMD ["/fixture"]'
                    docker("import", "--change", cmd, "--change", f"LABEL fixture.version={version}", "-", ref, data=rootfs)
                    if not publish:
                        return None
                    text = docker("push", ref)[0]
                    found = re.findall(rf"^{version}: digest: (sha256:[0-9a-f]{{64}}) size: \d+$",
                                       text, re.MULTILINE)
                    self.assertEqual(len(found), 1)
                    immutable = ref.rsplit(":", 1)[0] + "@" + found[0]
                    refs.add(immutable)
                    size = int(docker("image", "inspect", "--format", "{{.Size}}", ref)[0])
                    docker("image", "rm", ref, check=False)
                    docker("image", "rm", immutable, check=False)
                    return found[0], str(size)

                make("form", "old")
                make("auth", "old")
                docker(*compose_args, "up", "-d", "--pull", "never")
                adapter = backend.Docker(directory, executable=executable, home=directory)
                deployment = backend.Deployment(directory, adapter, sleep=lambda _: time.sleep(0.1),
                                                free_bytes=lambda: 20 * 1024**3, rollback_namespace=f"{name}-rollback")
                old = deployment.snapshot("form")
                sha = "a" * 40
                # Change image config so old/new content IDs differ even with a shared fixture layer.
                # Docker import assigns creation timestamps, but separate manifest identities are verified below.
                form_digest, form_size = make("form", sha[:7], publish=True)
                auth_digest, auth_size = make("auth", sha[:7], publish=True)
                backend.entry(["batch", "1", sha, "2", "form", form_digest, form_size,
                               "userauth", auth_digest, auth_size],
                              directory, adapter, sleep=lambda _: time.sleep(0.1),
                              free_bytes=lambda: 20 * 1024**3, rollback_namespace=f"{name}-rollback")
                self.assertEqual(deployment.read_key("form"), sha[:7])
                self.assertEqual(deployment.read_key("userauth"), sha[:7])
                current = deployment.snapshot("form")
                expected_id = adapter.run("image", "inspect", "--format", "{{.Id}}",
                                          f"{repository}/form@{form_digest}")
                self.assertEqual(current["old_id"], expected_id)

                new_sha = "b" * 40
                bad_digest, bad_size = make("form", new_sha[:7], fail=True, publish=True)
                with self.assertRaises(backend.DeployError):
                    backend.entry(["batch", "2", new_sha, "2", "form", bad_digest, bad_size],
                                  directory, adapter, sleep=lambda _: time.sleep(0.1),
                                  free_bytes=lambda: 20 * 1024**3, rollback_namespace=f"{name}-rollback")
                self.assertEqual(deployment.read_key("form"), sha[:7])
                self.assertEqual(deployment.snapshot("form"), current)
                self.assertFalse(deployment.journal_path.exists())
                self.assertIn("UNRELATED_SECRET=fixture", env.read_text())
                self.assertNotIn("UNRELATED_SECRET", (directory / ".fresh-backend-retained.json").read_text())
                self.assertIsNotNone(old["old_id"])
                # Exercise actual Docker image listing and exact cleanup after
                # the third healthy generation, while retaining the previous.
                for run, next_sha in ((3, "c" * 40), (4, "d" * 40)):
                    next_digest, next_size = make("form", next_sha[:7], publish=True)
                    backend.entry(["batch", str(run), next_sha, "2", "form", next_digest, next_size],
                                  directory, adapter, sleep=lambda _: time.sleep(0.1),
                                  free_bytes=lambda: 20 * 1024**3, rollback_namespace=f"{name}-rollback")
                self.assertNotEqual(docker("image", "inspect", f"{repository}/form:{sha[:7]}", check=False)[1], 0)
                self.assertEqual(docker("image", "inspect", f"{repository}/form:{'c' * 7}", check=False)[1], 0)
                self.assertEqual(backend.load_state(deployment.retention_path, {})["pending"], [])
            finally:
                cleanup_local([(*compose_args, "down", "--remove-orphans"),
                               *(("image", "rm", ref) for ref in sorted(refs)),
                               ("rm", "-f", name)])


if __name__ == "__main__":
    unittest.main()
