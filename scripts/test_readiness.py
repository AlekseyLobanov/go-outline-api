"""The report must not manufacture successful execution from absent Go events."""
import io
import json
import unittest

import readiness


MODULE = "github.com/AlekseyLobanov/go-outline-api"


def event(action, test=None, **extra):
    value = {"Action": action, "Package": MODULE}
    if test:
        value["Test"] = test
    return value | extra


def manifest():
    return {
        "operations": {
            "documents.info": {"scenarios": ["TestIntegration/read/document"], "exception": None},
            "documents.update": {"scenarios": ["TestIntegration/write/edit", "TestIntegration/write/race"], "exception": None},
            "auth.delete": {"scenarios": [], "exception": {"category": "disposable_profile", "reason": "Disposable profile excluded", "source": "README.md"}},
        }
    }


class ReadinessTest(unittest.TestCase):
    def report(self, events):
        return readiness.summarize(events, manifest())

    def test_partial_run_does_not_pass_unselected_operations(self):
        report = self.report([
            event("run", "TestIntegration"), event("run", "TestIntegration/read/document"),
            event("pass", "TestIntegration/read/document"), event("pass", "TestIntegration"), event("pass"),
        ])
        self.assertEqual(report["operations"]["documents.info"]["status"], "passed")
        self.assertEqual(report["operations"]["documents.update"]["status"], "not_exercised")
        self.assertEqual(report["operations"]["auth.delete"]["status"], "excluded")
        self.assertFalse(report["complete"])

    def test_skipped_parent_is_not_execution_or_success(self):
        report = self.report([event("run", "TestIntegration"), event("skip", "TestIntegration"), event("pass")])
        self.assertEqual(report["operations"]["documents.info"]["status"], "skipped")
        self.assertFalse(report["complete"])

    def test_a_failure_dominates_another_successful_scenario(self):
        report = self.report([
            event("run", "TestIntegration/write/edit"), event("pass", "TestIntegration/write/edit"),
            event("run", "TestIntegration/write/race"), event("fail", "TestIntegration/write/race"),
            event("fail", "TestIntegration"), event("fail"),
        ])
        self.assertEqual(report["operations"]["documents.update"]["status"], "failed")
        self.assertFalse(report["complete"])

    def test_pass_event_without_run_and_truncated_run_stay_unexercised(self):
        for events in [
            [event("pass", "TestIntegration/read/document")],
            [event("run", "TestIntegration/read/document")],
        ]:
            with self.subTest(events=events):
                report = self.report(events)
                self.assertEqual(report["operations"]["documents.info"]["status"], "not_exercised")
                self.assertFalse(report["complete"])

    def test_all_required_scenarios_and_root_package_must_pass(self):
        events = [event("run", "TestIntegration")]
        for name in ["read/document", "write/edit", "write/race"]:
            events += [event("run", "TestIntegration/" + name), event("pass", "TestIntegration/" + name)]
        events += [event("pass", "TestIntegration"), event("pass")]
        self.assertTrue(self.report(events)["complete"])
        self.assertFalse(self.report(events[:-1])["complete"])
        self.assertFalse(self.report(events + [event("fail")])["complete"])

    def test_filtered_sibling_does_not_hide_unexecuted_required_scenario(self):
        events = [event("run", "TestIntegration"), event("run", "TestIntegration/read/document"), event("pass", "TestIntegration/read/document"),
                  event("run", "TestIntegration/write/edit"), event("pass", "TestIntegration/write/edit"), event("pass", "TestIntegration"), event("pass")]
        report = self.report(events)
        self.assertEqual(report["operations"]["documents.update"]["status"], "passed")
        self.assertEqual(report["scenarios"]["TestIntegration/write/race"]["status"], "not_exercised")
        self.assertFalse(report["complete"])

    def test_raw_output_and_other_package_results_are_not_reported(self):
        events = [event("output", "TestIntegration", Output="token=secret and document body"),
                  {"Action": "run", "Test": "TestIntegration/read/document", "Package": "other"},
                  {"Action": "pass", "Test": "TestIntegration/read/document", "Package": "other"}]
        report = self.report(events)
        self.assertNotIn("secret", json.dumps(report))
        self.assertEqual(report["operations"]["documents.info"]["status"], "not_exercised")

    def test_malformed_event_stream_fails_without_echoing_content(self):
        with self.assertRaisesRegex(ValueError, "invalid Go event on line 1"):
            readiness.read_events(io.StringIO("secret token\n"))
        with self.assertRaisesRegex(ValueError, "invalid Go event on line 1"):
            readiness.read_events(io.StringIO("[]\n"))


if __name__ == "__main__":
    unittest.main()
