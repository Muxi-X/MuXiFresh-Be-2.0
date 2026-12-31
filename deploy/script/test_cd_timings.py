from datetime import datetime, timezone
import json
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

from backend_release import SERVICES
from cd_timings import analyze, markdown, parse_timestamp, selected_services, simulate_pull_workers


def line(second, message, prefix=""):
    return f"{prefix}2026-12-30T13:12:{second:02d}.1234567Z {message}\n"


def plan(services):
    return line(0, "  SERVICES_JSON: " + json.dumps(services))


def group(service, offset=0, alias=None, pull=2, recreate=3, tail=4, prefix=""):
    compose = alias or service
    events = [
        (offset + 1, f"##[group]Deploy {service}"),
        (offset + 2, f"{compose} Pulling"),
        (offset + 3, "1a2b3c4d5e6f Pulling fs layer"),
        (offset + 2 + pull, f"{compose} Pulled"),
        (offset + 3 + pull, f"Container {compose}  Recreate"),
        (offset + 3 + pull + recreate, f"Container {compose}  Recreated"),
        (offset + 3 + pull + recreate + tail, f"Deployed {service}"),
        (offset + 4 + pull + recreate + tail, "##[endgroup]"),
    ]
    return [line(ts, message, prefix) for ts, message in events]


class TimingTests(unittest.TestCase):
    def test_historical_log_phase_markers_and_auth_alias(self):
        prefix = "deploy\tUNKNOWN STEP\t"
        lines = [plan(["form", "userauth"])]
        lines += group("form", prefix=prefix)
        lines += group("userauth", offset=20, alias="auth", pull=4, prefix=prefix)
        report = analyze(lines)
        self.assertEqual(report["scope"], "incremental")
        self.assertTrue(report["coverage_complete"])
        self.assertTrue(report["timing_complete"])
        self.assertEqual(report["service_group_wall_seconds"], 34.0)
        self.assertEqual(report["services"], [
            {
                "service": "form", "status": "succeeded", "total_seconds": 12,
                "pull_seconds": 2, "recreate_seconds": 3,
                "post_recreate_to_success_seconds": 4, "other_seconds": 3,
                "rollback_seconds": None, "timing_complete": True,
            },
            {
                "service": "userauth", "status": "succeeded", "total_seconds": 14,
                "pull_seconds": 4, "recreate_seconds": 3,
                "post_recreate_to_success_seconds": 4, "other_seconds": 3,
                "rollback_seconds": None, "timing_complete": True,
            },
        ])
        self.assertEqual(report["pull_model"]["serial_pull_seconds"], 6)
        models = report["pull_model"]["worker_models"]
        self.assertEqual([m["simulated_makespan_seconds"] for m in models], [6, 4, 4])
        self.assertEqual([m["simulated_saving_seconds"] for m in models], [0, 2, 2])

    def test_actions_timestamp_precision_on_strict_iso_parser(self):
        # Python 3.10 fromisoformat accepts only 3/6 fractional digits. A
        # strict stand-in makes this regression reproducible on newer CI.
        def strict_fromisoformat(value):
            if "." in value and len(value.split(".")[1].split("+")[0]) not in (3, 6):
                raise ValueError("unsupported fractional precision")
            return datetime.fromisoformat(value)

        with patch("cd_timings.datetime") as parser:
            parser.fromisoformat.side_effect = strict_fromisoformat
            for fraction, microsecond in (
                ("", 0), (".1", 100000), (".123", 123000), (".123456", 123456),
                (".1234567", 123456), (".999999999", 999999),
            ):
                with self.subTest(fraction=fraction):
                    self.assertEqual(
                        parse_timestamp(f"2026-12-30T13:12:00{fraction}Z"),
                        datetime(2026, 12, 30, 13, 12, tzinfo=timezone.utc, microsecond=microsecond),
                    )
            report = analyze([plan(["form"]), *group("form")])
            self.assertTrue(report["timing_complete"])
            self.assertEqual(report["services"][0]["pull_seconds"], 2)

    def test_full_scope_is_planned_coverage_not_observed_count(self):
        # A full run interrupted after one service cannot be called incremental.
        report = analyze([plan(list(SERVICES)), *group("form")])
        self.assertEqual(report["scope"], "full")
        self.assertFalse(report["coverage_complete"])
        self.assertFalse(report["timing_complete"])
        self.assertIsNone(report["service_group_wall_seconds"])
        self.assertIsNone(report["pull_model"])

    def test_failed_and_truncated_groups_preserve_only_observed_intervals(self):
        failed = group("form")
        failed.pop(-2)  # no runner success sentinel (e.g. nonzero SSH exit)
        report = analyze([plan(["form"]), *failed])
        row = report["services"][0]
        self.assertEqual(row["status"], "unconfirmed")
        self.assertEqual(row["pull_seconds"], 2)
        self.assertEqual(row["recreate_seconds"], 3)
        self.assertIsNone(row["post_recreate_to_success_seconds"])
        self.assertIsNone(row["rollback_seconds"])
        self.assertIsNone(report["pull_model"])

        truncated = analyze([plan(["form"]), *group("form")[:-1]])
        self.assertEqual(truncated["services"][0]["status"], "incomplete")
        self.assertIsNone(truncated["services"][0]["total_seconds"])
        self.assertIsNone(truncated["pull_model"])

    def test_duplicate_markers_in_rollback_not_misreported_as_normal(self):
        lines = group("form")
        lines.insert(5, line(7, "Container form  Recreate"))
        report = analyze([plan(["form"]), *lines])
        self.assertTrue(report["coverage_complete"])
        self.assertFalse(report["timing_complete"])
        self.assertIsNone(report["services"][0]["recreate_seconds"])
        self.assertIsNone(report["pull_model"])

    def test_missing_markers_do_not_prevent_proven_success_but_no_benchmark(self):
        lines = [
            plan(["form"]),
            line(1, "##[group]Deploy form"),
            line(5, "Deployed form"),
            line(6, "##[endgroup]"),
        ]
        report = analyze(lines)
        self.assertTrue(report["coverage_complete"])
        self.assertFalse(report["timing_complete"])
        self.assertIsNone(report["services"][0]["pull_seconds"])
        self.assertIsNone(report["pull_model"])

    def test_without_plan_requires_explicit_override(self):
        self.assertEqual(analyze(group("form"))["scope"], "unknown")
        self.assertFalse(analyze(group("form"))["coverage_complete"])
        self.assertTrue(analyze(group("form"), expected=["form"])["coverage_complete"])
        conflict = analyze([plan(["gateway"]), *group("form")], expected=["form"])
        self.assertEqual(conflict["scope"], "unknown")
        self.assertFalse(conflict["coverage_complete"])
        self.assertIsNone(conflict["planned_services"])

    def test_malformed_plan_never_allows_override_to_hide_missing_services(self):
        for message in (
            'SERVICES_JSON: not-json',
            'SERVICES_JSON: ["form","gateway"] trailing',
            '\x1b[32mSERVICES_JSON: ["form","gateway"]\x1b[0m',
        ):
            report = analyze([line(0, message), *group("form")], expected=["form"])
            self.assertFalse(report["coverage_complete"])
            self.assertIsNone(report["pull_model"])

    def test_reversed_phase_markers_with_identical_timestamp_are_not_ordered(self):
        lines = group("form")
        lines[4] = line(8, "Container form  Recreated")
        lines[5] = line(8, "Container form  Recreate")
        report = analyze([plan(["form"]), *lines])
        self.assertTrue(report["coverage_complete"])
        self.assertFalse(report["timing_complete"])
        self.assertIsNone(report["services"][0]["recreate_seconds"])
        self.assertIsNone(report["pull_model"])

    def test_bad_plan_duplicate_services_order_and_unclosed_group(self):
        for value in (["form", "form"], ["unknown"], [], [True], "form"):
            with self.assertRaises(ValueError):
                selected_services(value)
        duplicate = analyze([plan(["form"]), *group("form"), *group("form", offset=20)])
        self.assertFalse(duplicate["coverage_complete"])
        wrong_order = analyze([plan(["form", "gateway"]), *group("gateway"), *group("form", offset=20)])
        self.assertFalse(wrong_order["coverage_complete"])
        missing_end = analyze([plan(["form", "gateway"]), *group("form")[:-1], *group("gateway", offset=20)])
        self.assertEqual(missing_end["services"][0]["status"], "incomplete")
        self.assertFalse(missing_end["coverage_complete"])

    def test_backward_timestamp_rejected_and_nested_groups(self):
        lines = group("form")
        lines.insert(4, line(1, "out of order"))
        report = analyze([plan(["form"]), *lines])
        self.assertFalse(report["timing_complete"])
        self.assertIsNone(report["services"][0]["pull_seconds"])

        lines = group("form")
        lines.insert(3, line(3, "##[group]detail"))
        lines.insert(4, line(3, "##[endgroup]"))
        report = analyze([plan(["form"]), *lines])
        self.assertTrue(report["timing_complete"])

    def test_scope_model_incremental_and_no_content_leaked(self):
        secret = "SECRET_VALUE_FOR_TEST_ONLY"
        lines = [plan(["form"]), line(0, f"SSH_PRIVATE_KEY: {secret}"), *group("form")]
        report = analyze(lines)
        self.assertEqual(report["pull_model"]["worker_models"][-1]["simulated_saving_seconds"], 0)
        self.assertNotIn(secret, json.dumps(report))
        self.assertNotIn(secret, markdown(report))
        self.assertIn("not a measured speedup", markdown(report))
        self.assertEqual(simulate_pull_workers([3, 4, 2, 5], 2), 9)

    def test_cli_json_entry_point(self):
        script = Path(__file__).with_name("cd_timings.py")
        report = subprocess.check_output(
            [sys.executable, str(script), "--json", "--expected-services", "form"],
            input="".join(group("form")), text=True,
        )
        self.assertTrue(json.loads(report)["timing_complete"])


if __name__ == "__main__":
    unittest.main()
