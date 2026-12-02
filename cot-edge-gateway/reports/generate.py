#!/usr/bin/env python3
"""Regenerate measured local-loopback smoke and parser microbenchmark reports.

Run from any directory: python3 reports/generate.py --go /path/to/go
The selected Go command uses its normal environment; set GOCACHE, CGO_ENABLED,
CC, etc. explicitly if needed. Output is captured directly from go test -json.
"""
import argparse
import datetime
import json
import platform
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parent.parent


def run(go, name, args, method):
    started = datetime.datetime.now(datetime.timezone.utc).isoformat()
    result = subprocess.run([go, "test", *args, "-json"], cwd=ROOT,
                            capture_output=True, text=True, check=False)
    if result.returncode:
        raise RuntimeError(f"{name} failed ({result.returncode}):\n{result.stdout}\n{result.stderr}")
    records = [json.loads(line) for line in result.stdout.splitlines()]
    if not any(r.get("Action") == "pass" and "Package" in r and "Test" not in r for r in records):
        raise RuntimeError(f"{name}: no successful package result")
    report = {
        "method": method,
        "command": [go, "test", *args, "-json"],
        "go_version": subprocess.check_output([go, "version"], cwd=ROOT, text=True).strip(),
        "platform": platform.platform(),
        "started_utc": started,
        "output": "".join(record.get("Output", "") for record in records),
        "result": "pass",
    }
    (ROOT / "reports" / f"{name}.json").write_text(json.dumps(report, indent=2) + "\n")
    print(f"wrote reports/{name}.json")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--go", default="go", help="Go executable (default: go on PATH)")
    options = parser.parse_args()
    run(options.go, "smoke", ["./internal/app", "-run", "^TestLoopback$", "-count=1"],
        "Real loopback TCP, UDP, REST and gRPC integration test; no mock upstream involved.")
    run(options.go, "benchmark", ["./internal/cot", "-run", "^$", "-bench", "BenchmarkParse", "-benchmem", "-count=1"],
        "In-process CoT XML parsing and normalization microbenchmark; excludes network and disk.")


if __name__ == "__main__":
    main()
