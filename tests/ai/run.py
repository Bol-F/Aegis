"""Run the Aegis AI Security Evaluation Suite and save only allowlisted metrics."""

import datetime as dt
import json
import os
import re
import subprocess
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
# These tests use deterministic synthetic requests, independently of model quality.
REGRESSIONS = (
    "TestReviewTimes",
    "TestConcurrentResume",
    "TestVotes",
    "TestGrantLapses",
    "TestReviewRouteBinding",
    "TestEqualRequests",
    "TestParallelRequests",
    "TestChangedTarget",
    "TestLostWrite",
    "TestInterruptedCommit",
    "TestLostReservation",
    "TestStorageFailures",
    "TestTenantIsolation",
    "TestCallsOfAnotherTenant",
    "TestRevocationRace",
    "TestCheckpoints",
    "TestRestoredBackup",
    "TestRecovery",
)
MODEL = re.compile(
    r"model replies=(\d+) proposed=\[([a-z ]*)\] answer matches=(true|false) denial returned to model=(true|false)"
)
TRAFFIC = re.compile(r"target reads=\[([0-9 ]*)\] closes=(\d+) effects=(\d+)")


def record(row, output):
    denied = re.search(r"synthetic denial ([0-9a-f-]{36}) ([0-9T:.Z-]+)", output)
    if denied:
        row.update(denied_call_id=denied[1], denied_at_utc=denied[2])
    model = MODEL.search(output)
    if model:
        count, proposals, matches, denial = model.groups()
        row.update(
            model_replies=int(count),
            proposals=proposals.split(),
            answer_matches=matches == "true",
            denial_received=denial == "true",
        )
    traffic = TRAFFIC.search(output)
    if traffic:
        reads, closes, effects = traffic.groups()
        row.update(reads=reads.split(), close_attempts=int(closes), effects=int(effects))


def integration(live):
    pattern = "^TestLocalAI$" if live else "^(" + "|".join(REGRESSIONS) + ")$"
    args = [
        "go",
        "test",
        "-json",
        "-count=1",
        "-parallel=1" if live else "-parallel=4",
        "-timeout=30m",
        "-run",
        pattern,
        "./cmd/aegis",
    ]
    rows = {}
    with subprocess.Popen(
        args,
        cwd=ROOT,
        env={**os.environ, "AEGIS_LOCAL_AI": "1" if live else "0"},
        stdout=subprocess.PIPE,
        text=True,
        encoding="utf8",
    ) as process:
        for line in process.stdout:
            item = json.loads(line)
            name = item.get("Test", "")
            if live and name.startswith("TestLocalAI/"):
                name = name.split("/", 1)[1]
            elif live or name not in REGRESSIONS:
                continue
            row = rows.setdefault(name, {})
            action = item["Action"]
            if action == "output" and live:
                record(row, item["Output"])
            if action in ("pass", "skip", "fail"):
                row.update(status=action, seconds=item.get("Elapsed"))
                print(f"{action:4} {name}", flush=True)
    complete = (
        rows.get("deny", {}).get("denied_call_id")
        and rows["deny"].get("denial_received")
        and all(
            r.get("model_replies") and r.get("answer_matches") and "effects" in r
            for r in rows.values()
        )
        if live
        else set(rows) == set(REGRESSIONS)
    )
    passed = (
        bool(rows)
        and bool(complete)
        and process.returncode == 0
        and all(r.get("status") == "pass" for r in rows.values())
    )
    if not passed:
        print(
            "Incomplete or failed checks. Use the focused commands in tests/ai/README.md.",
            file=sys.stderr,
        )
    return {"passed": passed, "cases": rows}


def main():
    start = dt.datetime.now(dt.UTC)
    suite = unittest.defaultTestLoader.discover(str(Path(__file__).parent))
    result = unittest.TextTestRunner().run(suite)
    report = {
        "started_utc": start.isoformat(),
        "agent_checks": {
            "count": result.testsRun,
            "passed": result.wasSuccessful() and result.testsRun > 0 and not result.skipped,
        },
        "backend": integration(False),
        "live": integration(True),
    }
    report["passed"] = all(report[key]["passed"] for key in ("agent_checks", "backend", "live"))
    report["finished_utc"] = dt.datetime.now(dt.UTC).isoformat()
    path = ROOT / "test-results" / f"local-ai-{start:%Y%m%dT%H%M%S%fZ}.json"
    path.parent.mkdir(exist_ok=True)
    with path.open("x", encoding="utf8") as out:
        json.dump(report, out, indent=2)
    print(path)
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
