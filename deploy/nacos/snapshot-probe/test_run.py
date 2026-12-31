"""Pure regressions for fixture runner safety; no Docker, network or secrets."""
import subprocess
import unittest
from unittest.mock import patch

import run


class RunTests(unittest.TestCase):
    def test_timeout_omits_full_argv_and_output(self):
        sentinel = "synthetic-secret-sentinel"
        error = subprocess.TimeoutExpired(["docker", sentinel], 60, output=sentinel)
        with patch.object(run.subprocess, "run", side_effect=error):
            with self.assertRaises(subprocess.TimeoutExpired) as raised:
                run.cmd(["docker", sentinel])
        self.assertNotIn(sentinel, str(raised.exception))
        self.assertIsNone(raised.exception.output)

    def test_generated_docker_credentials_not_in_argv(self):
        with patch.object(run, "cmd") as cmd, patch.object(run, "assert_free"), \
                patch.object(run, "post", return_value=200):
            run.start("v2.5.2", "synthetic-container", "fake")
        args = cmd.call_args.args[0]
        env = cmd.call_args.kwargs["env"]
        for key in ("NACOS_AUTH_TOKEN", "NACOS_AUTH_IDENTITY_VALUE"):
            self.assertIn(key, args)
            self.assertNotIn(env[key], args)

    def test_legacy_login_transport_failure_is_bounded(self):
        with patch.object(run, "post", side_effect=OSError) as post, \
                patch.object(run.time, "sleep"):
            self.assertIsNone(run.legacy_login_status("fake"))
        self.assertEqual(post.call_count, 3)


if __name__ == "__main__":
    unittest.main()
