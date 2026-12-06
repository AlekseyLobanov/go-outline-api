"""Exercise the full/handwritten coverage gate with controlled Go profiles."""
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


class CoverageTest(unittest.TestCase):
    def run_profile(self, lines):
        with tempfile.TemporaryDirectory() as directory:
            profile = Path(directory) / "coverage.out"
            profile.write_text("mode: atomic\n" + "\n".join(lines) + "\n")
            return subprocess.run(
                [sys.executable, str(Path(__file__).with_name("coverage.py")), str(profile)],
                capture_output=True, text=True, check=False,
            )

    def test_generated_statements_cannot_hide_low_total_coverage(self):
        result = self.run_profile([
            "example/pkg/client.go:1.1,2.1 1 1",
            "example/pkg/operations.gen.go:1.1,2.1 9 0",
        ])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("all 10.0%", result.stdout)

    def test_generated_coverage_cannot_hide_low_handwritten_coverage(self):
        result = self.run_profile([
            "example/pkg/client.go:1.1,2.1 1 0",
            "example/pkg/operations.gen.go:1.1,2.1 9 1",
        ])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("handwritten 0.0%", result.stdout)

    def test_threshold_is_inclusive(self):
        result = self.run_profile([
            "example/pkg/client.go:1.1,2.1 7 1",
            "example/pkg/client.go:3.1,4.1 3 0",
        ])
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_empty_profile_cannot_pass(self):
        self.assertNotEqual(self.run_profile([]).returncode, 0)


if __name__ == "__main__":
    unittest.main()
