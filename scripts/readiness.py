#!/usr/bin/env python3
"""Summarize one `go test -json -count=1` run using the capability manifest.

Output text from tests is deliberately ignored: it can contain server content.
This adapter reports observed events; it does not provision or run a server.
"""
import argparse
import hashlib
import json
import re
from pathlib import Path


MODULE = "github.com/AlekseyLobanov/go-outline-api"
TEST_NAME = re.compile(r"TestIntegration(?:/[A-Za-z0-9_.-]+)*\Z")


def read_events(stream):
    events = []
    for number, line in enumerate(stream, 1):
        if not line.strip():
            continue
        try:
            value = json.loads(line)
            if not isinstance(value, dict) or not isinstance(value.get("Action"), str):
                raise ValueError()
        except (ValueError, TypeError):
            raise ValueError(f"invalid Go event on line {number}") from None
        events.append(value)
    return events


def summarize(events, manifest):
    started, terminal = set(), {}
    package_pass, package_fail = False, False
    for event in events:
        if event.get("Package") != MODULE:
            continue
        action, name = event.get("Action"), event.get("Test")
        if not name:
            package_pass |= action == "pass"
            package_fail |= action == "fail"
            continue
        if not isinstance(name, str) or not TEST_NAME.fullmatch(name):
            continue
        if action == "run":
            started.add(name)
        elif action in {"pass", "fail", "skip"} and name in started:
            # A failed repeat must not be overwritten by a later successful one.
            if terminal.get(name) != "failed":
                terminal[name] = {"pass": "passed", "fail": "failed", "skip": "skipped"}[action]

    def scenario_status(name):
        if name in terminal:
            return terminal[name]
        parent = name
        while "/" in parent:
            parent = parent.rsplit("/", 1)[0]
            if terminal.get(parent) == "skipped":
                return "skipped"
        return "not_exercised"

    scenario_names = sorted({name for entry in manifest["operations"].values() for name in entry["scenarios"]})
    scenarios = {name: {"status": scenario_status(name)} for name in scenario_names}
    for entry in scenarios.values():
        if entry["status"] == "skipped":
            entry["reason"] = "scenario_or_parent_skipped; see declared fixture requirements"
    operations = {}
    required_scenarios = set()
    for op, entry in sorted(manifest["operations"].items()):
        states = {scenarios[name]["status"] for name in entry["scenarios"]}
        exception = entry.get("exception")
        if "failed" in states:
            status = "failed"
        elif "passed" in states:
            status = "passed"
        elif exception:
            status = "excluded"
        elif "skipped" in states:
            status = "skipped"
        else:
            status = "not_exercised"
        result = {"status": status, "scenarios": entry["scenarios"]}
        if exception:
            result["exception"] = exception
        if not exception:
            required_scenarios.update(entry["scenarios"])
        operations[op] = result
    complete = (
        terminal.get("TestIntegration") == "passed" and package_pass and not package_fail
        and all(value["status"] in {"passed", "excluded"} for value in operations.values())
        and all(scenarios[name]["status"] == "passed" for name in required_scenarios)
    )
    return {
        "complete": complete,
        "integration_status": terminal.get("TestIntegration", "not_exercised"),
        "package_status": "failed" if package_fail else "passed" if package_pass else "not_exercised",
        "operations": operations,
        "scenarios": scenarios,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("events", type=Path, help="Go JSON event file from one SDK root-package run")
    parser.add_argument("--manifest", type=Path, default=Path(__file__).resolve().parents[1] / "spec/capabilities.json")
    parser.add_argument("--sdk-sha", required=True, help="Exact 40-character commit tested by the job")
    parser.add_argument("--outline-version", required=True)
    parser.add_argument("--outline-image", required=True, help="Image identifier recorded by the trusted provisioning job")
    parser.add_argument("--storage-profile", required=True, choices=["persistent-dev-local", "clean-local", "s3-post", "s3-put"])
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--require-complete", action="store_true", help="Fail unless all required scenarios and contracts were verified")
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9a-f]{40}", args.sdk_sha):
        parser.error("--sdk-sha must contain exactly 40 lowercase hexadecimal characters")
    root = Path(__file__).resolve().parents[1]
    try:
        manifest_bytes = args.manifest.read_bytes()
        manifest = json.loads(manifest_bytes)
        with args.events.open() as stream:
            report = summarize(read_events(stream), manifest)
    except (OSError, ValueError, KeyError, TypeError):
        parser.error("could not read a valid manifest and Go event stream")
    if args.outline_version != manifest["server_version"]:
        parser.error("--outline-version disagrees with the supported manifest version")
    report["profile_exceptions"] = manifest.get("profile_exceptions", [])
    report["metadata"] = {
        "sdk_sha": args.sdk_sha,
        "outline_version": args.outline_version,
        "outline_image": args.outline_image,
        "storage_profile": args.storage_profile,
        "spec_sha256": hashlib.sha256((root / "spec/outline.json").read_bytes()).hexdigest(),
        "manifest_sha256": hashlib.sha256(manifest_bytes).hexdigest(),
        "generator": manifest["generator"],
        "generator_sha256": hashlib.sha256((root / "tools/generate.py").read_bytes()).hexdigest(),
    }
    args.output.write_text(json.dumps(report, indent=2) + "\n")
    counts = {}
    for value in report["operations"].values():
        counts[value["status"]] = counts.get(value["status"], 0) + 1
    print(json.dumps({"complete": report["complete"], "operation_counts": counts}, sort_keys=True))
    if args.require_complete and not report["complete"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
