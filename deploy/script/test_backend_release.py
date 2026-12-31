import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import backend_release as release


def run(number, conclusion="success", status="completed", event="push", branch="main"):
    return {
        "id": number,
        "event": event,
        "head_branch": branch,
        "run_number": number,
        "head_sha": f"{number:040x}",
        "status": status,
        "conclusion": conclusion,
    }


def jobs(*entries):
    return {"jobs": list(entries), "total_count": len(entries)}


def deploy_job(conclusion="failure", started="2026-12-27T18:00:00Z", name="deploy (form)"):
    return {"name": name, "conclusion": conclusion, "started_at": started}


class ReleasePlanTests(unittest.TestCase):
    def test_cancelled_pending_reconciles_from_last_success(self):
        runs = [run(10), run(11, "cancelled"), run(12, "cancelled"), run(13, None, "in_progress")]
        base, _ = release.baseline_for(runs, 13, 1, lambda _: jobs())
        self.assertEqual(base, run(10)["head_sha"])
        self.assertEqual(release.select_services(["app/form/a.go", "app/userauth/b.go"]), ["form", "userauth"])

    def test_pr_validation_number_does_not_force_full_deploy(self):
        runs = [run(10), run(11, "failure", event="pull_request", branch="feature"), run(12, None, "in_progress")]
        def invalid_lookup(_):
            self.fail("PR validation must not be queried as a production deploy")
        base, _ = release.baseline_for(runs, 12, 1, invalid_lookup)
        self.assertEqual(base, run(10)["head_sha"])

    def test_successful_pr_does_not_become_baseline_or_block_rerun(self):
        runs = [run(10), run(11, event="pull_request", branch="main"), run(12, None, "in_progress"),
                run(13, event="pull_request", branch="feature")]
        self.assertEqual(release.baseline_for(runs, 12, 1, lambda _: jobs())[0], run(10)["head_sha"])
        release.ensure_fresh(runs, 12, 2, lambda _: jobs())

    def test_pr_run_cannot_be_current_production_history(self):
        with patch.object(release, "api", return_value={"workflow_runs": [run(11, event="pull_request", branch="main")]}):
            with self.assertRaises(RuntimeError):
                release.history("owner/repo", 11, 11, run(11)["head_sha"])

    def test_partial_deploy_overrides_diff_even_if_changes_reverted(self):
        runs = [run(10), run(11, "failure"), run(12, None, "in_progress")]
        base, _ = release.baseline_for(runs, 12, 1, lambda _: jobs(deploy_job()))
        self.assertIsNone(base)
        # New single deploy job also counts, including cancellation during SSH.
        base, _ = release.baseline_for(
            runs, 12, 1, lambda _: jobs(deploy_job("cancelled", name="deploy"))
        )
        self.assertIsNone(base)

    def test_compile_failure_no_deploy_can_keep_narrow_diff(self):
        runs = [run(10), run(11, "failure"), run(12, None, "in_progress")]
        base, _ = release.baseline_for(runs, 12, 1, lambda _: jobs(deploy_job("skipped", None)))
        self.assertEqual(base, run(10)["head_sha"])

    def test_incomplete_or_unavailable_history_reconciles_all(self):
        runs = [run(10), run(12, None, "in_progress")]
        self.assertIsNone(release.baseline_for(runs, 12, 1, lambda _: jobs())[0])
        self.assertIsNone(release.baseline_for([run(12, None, "in_progress")], 12, 1, lambda _: jobs())[0])
        runs.insert(1, run(11, "failure"))
        self.assertIsNone(release.baseline_for(runs, 12, 1, lambda _: {"total_count": 101, "jobs": []})[0])
        def unavailable(_):
            raise subprocess.CalledProcessError(1, "gh")
        self.assertIsNone(release.baseline_for(runs, 12, 1, unavailable)[0])

    def test_reject_old_rerun_even_if_newer_waiting(self):
        runs = [run(10), run(11, None, "in_progress"), run(12, None, "queued")]
        with self.assertRaises(RuntimeError):
            release.ensure_fresh(runs, 11, 2, lambda _: jobs())
        self.assertIsNone(release.baseline_for(runs[:2], 11, 2, lambda _: jobs())[0])

    def test_active_revision_allowed_with_newer_pending_cancellation(self):
        runs = [run(10), run(11, None, "in_progress"), run(12, "cancelled"), run(13, None, "queued")]
        self.assertEqual(release.baseline_for(runs, 11, 1, lambda _: jobs())[0], run(10)["head_sha"])
        runs[2] = run(12)
        with self.assertRaises(RuntimeError):
            release.ensure_fresh(runs, 11, 1, lambda _: jobs())

    def test_newer_partial_deploy_blocks_old_revision(self):
        with self.assertRaises(RuntimeError):
            release.ensure_fresh([run(10), run(11, "failure")], 10, 1, lambda _: jobs(deploy_job()))

    def test_global_files_rebuild_all_and_docs_do_not(self):
        for path in ("common/rpc/foo.go", "go.mod", "go.sum", ".github/workflows/deploy.yaml", "deploy/script/backend_release.py", "deploy/script/backend_artifacts.py"):
            self.assertEqual(release.select_services([path]), list(release.SERVICES))
        self.assertEqual(release.select_services(["README.md"]), [])

    def test_history_refuses_missing_current(self):
        with patch.object(release, "api", return_value={"workflow_runs": [run(10)]}):
            with self.assertRaises(RuntimeError):
                release.history("owner/repo", 11, 11, run(11)["head_sha"])

    def test_git_diff_includes_skipped_revision_and_deletion(self):
        previous_cwd = Path.cwd()
        with tempfile.TemporaryDirectory() as temp:
            try:
                os.chdir(temp)
                def git(*args):
                    return subprocess.check_output(["git", *args], text=True).strip()
                git("init", "-q")
                git("config", "user.name", "Test")
                git("config", "user.email", "test@example.invalid")
                for file in ("app/form/old.go", "app/userauth/handler.go"):
                    path = Path(file)
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_text("base")
                git("add", ".")
                git("commit", "-qm", "baseline")
                base = git("rev-parse", "HEAD")
                Path("app/form/old.go").unlink()
                git("add", "-A")
                git("commit", "-qm", "skipped deployment")
                Path("app/userauth/handler.go").write_text("new")
                git("commit", "-qam", "latest deployment")
                target = git("rev-parse", "HEAD")
                self.assertEqual(release.select_services(release.changed_paths(base, target)), ["form", "userauth"])
                self.assertIsNone(release.changed_paths(target, base))
            finally:
                os.chdir(previous_cwd)


if __name__ == "__main__":
    unittest.main()
