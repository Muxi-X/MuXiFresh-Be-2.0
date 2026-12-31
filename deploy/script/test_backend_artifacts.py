import json
from pathlib import Path
import tempfile
import unittest

from backend_artifacts import batch_args, record
from publish_timings import summarize
from batch_timings import analyze as analyze_batch

SHA = "a" * 40
DIGEST = "sha256:" + "b" * 64


class ArtifactTests(unittest.TestCase):
    def test_interleaved_batch_metrics_and_failure(self):
        def line(value):
            message = "FRESH_BACKEND_EVENT " + json.dumps(value)
            return "2026-12-30T13:12:00.1234567Z " + message
        def end(service, phase, status="ok"):
            return line({"service": service, "phase": phase, "event": "end",
                         "status": status, "elapsed_ms": 100, "untrusted": "SECRET"})
        events = [
            '2026-12-30T13:12:00Z SERVICES_JSON: ["form","userauth"]',
            end("userauth", "pull"), end("form", "pull"), end("batch", "prepull"),
            end("form", "recreate"), end("form", "container_stable"),
            line({"service":"form","event":"deployed"}),
            end("userauth", "recreate"), end("userauth", "container_stable"),
            line({"service":"userauth","event":"deployed"}),
            end("batch", "deployment"),
        ]
        result = analyze_batch(events)
        self.assertTrue(result["complete"])
        self.assertEqual(result["scope"], "incremental")
        self.assertNotIn("SECRET", json.dumps(result))
        failed = analyze_batch(events[:-3] + [end("userauth", "container_stable", "failed"),
                                               end("userauth", "rollback"), end("batch", "deployment", "failed")])
        self.assertFalse(failed["complete"])
        self.assertTrue(any(r["phase"] == "rollback" for r in failed["phase_records"]))
        self.assertFalse(analyze_batch(events[:-1])["complete"])

    def test_push_digest_output_only(self):
        result = record("form", SHA, 100, [
            "Layer already exists",
            f"{SHA[:7]}: digest: {DIGEST} size: 123",
        ])
        self.assertEqual(result, {"service": "form", "sha": SHA, "digest": DIGEST, "size": 100})
        for lines in ([], [f"other: digest: {DIGEST} size: 123"],
                      [f"{SHA[:7]}: digest: {DIGEST} size: 123"] * 2):
            with self.assertRaises(ValueError):
                record("form", SHA, 100, lines)

    def test_publish_log_counts_cache_and_errors_not_bytes(self):
        def line(second, message):
            return f"publish (form)\tUNKNOWN STEP\t2026-12-30T13:12:{second:02d}.1234567Z {message}"
        report = summarize([
            line(0, "echo Push attempt 1/5..."),
            line(1, "Push attempt 1/5..."),
            line(2, "abcdef123456: Layer already exists"),
            line(3, "HTTP 429 Too Many Requests"),
            line(4, "connection reset by peer"),
            line(5, "Push attempt 2/5..."),
            line(6, "abcdef123456: Pushed"),
            line(7, "Push succeeded on attempt 2!"),
        ])
        self.assertTrue(report["succeeded"])
        self.assertEqual(report["push_elapsed_seconds"], 6)
        self.assertEqual(report["attempts"][0]["cached_layers"], 1)
        self.assertEqual(report["attempts"][0]["rate_limit_signals"], 1)
        self.assertEqual(report["attempts"][0]["connection_signals"], 1)
        self.assertEqual(report["attempts"][1]["pushed_layers"], 1)
        self.assertIsNone(report["uploaded_bytes"])
        self.assertIsNone(report["transport_throughput"])

    def test_batch_exact_artifact_set_and_revision(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            for service in ("form", "userauth"):
                data = record(service, SHA, 123, [f"{SHA[:7]}: digest: {DIGEST} size: 123"])
                (root / f"backend-digest-{service}.json").write_text(json.dumps(data))
            self.assertEqual(
                batch_args(["form", "userauth"], SHA, "123", "2", root),
                ["batch", "123", SHA, "2", "form", DIGEST, "123", "userauth", DIGEST, "123"],
            )
            for selection in (["form"], ["userauth", "form"], ["form", "form"], ["bad"]):
                with self.assertRaises(ValueError):
                    batch_args(selection, SHA, "123", "2", root)
            with self.assertRaises(ValueError):
                batch_args(["form", "userauth"], "c" * 40, "123", "2", root)
            extra = root / "unexpected"
            extra.write_text("fixture")
            with self.assertRaises(ValueError):
                batch_args(["form", "userauth"], SHA, "123", "2", root)
            extra.unlink()
            missing = root / "backend-digest-userauth.json"
            backup = missing.read_bytes()
            missing.unlink()
            with self.assertRaises(ValueError):
                batch_args(["form", "userauth"], SHA, "123", "2", root)
            missing.write_bytes(backup)
            old = root / "backend-digest-form.json"
            record_data = json.loads(old.read_text())
            record_data["size"] = True
            old.write_text(json.dumps(record_data))
            with self.assertRaises(ValueError):
                batch_args(["form", "userauth"], SHA, "123", "2", root)


if __name__ == "__main__":
    unittest.main()
