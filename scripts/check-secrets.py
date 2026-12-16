#!/usr/bin/env python3
"""Run Gitleaks without printing matches, secrets or commit metadata."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def stop(reason):
    print(f"Secret check failed: {reason}", file=sys.stderr)
    return 2


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    scope = parser.add_mutually_exclusive_group(required=True)
    scope.add_argument("--dir", type=Path, help="isolated source tree without build caches")
    scope.add_argument("--staged", action="store_true", help="additions in the Git index")
    scope.add_argument("--history", action="store_true", help="all available Git refs")
    args = parser.parse_args()
    tool = ROOT / ".build/tools/gitleaks"
    if not tool.is_file():
        found = shutil.which("gitleaks")
        if not found:
            return stop("run ./scripts/install-gitleaks.sh first")
        tool = Path(found).resolve()
    if args.dir:
        if not args.dir.is_dir() or args.dir.is_symlink() or not any(args.dir.iterdir()):
            return stop("expected a nonempty source directory")
        command = ["dir", str(args.dir.resolve())]
    else:
        opts = ["--pre-commit", "--staged"] if args.staged else ["--log-opts=--all"]
        command = ["git", *opts, "."]
    # Use upstream rules, independent of the target tree's local exclusions.
    env = {k: v for k, v in os.environ.items() if not k.startswith("GITLEAKS_")}
    with tempfile.TemporaryDirectory() as work:
        config = Path(work, "rules.toml")
        config.write_text("[extend]\nuseDefault = true\n", encoding="utf-8")
        flags = ["--config", str(config), "--gitleaks-ignore-path", work,
                 "--no-banner", "--no-color", "--redact=100", "--log-level=error",
                 "--max-archive-depth=2", "--ignore-gitleaks-allow", "--exit-code=42",
                 "--report-format=json", "--report-path=-"]
        result = subprocess.run([tool, *command, *flags], cwd=ROOT, env=env, capture_output=True)
    if result.returncode not in (0, 42) or result.stderr.strip():
        return stop("scanner error, check the installation, Git checkout and input permissions")
    try:
        findings = json.loads(result.stdout)
    except (ValueError, UnicodeError):
        return stop("invalid scanner report")
    if not isinstance(findings, list) or bool(findings) != (result.returncode == 42):
        return stop("inconsistent scanner report")
    if findings:
        print(f"Found {len(findings)} potential secret(s). Values are hidden.", file=sys.stderr)
        for item in findings[:30]:
            print(f"  {item['File']!r}:{item['StartLine']} ({item['RuleID']})", file=sys.stderr)
        return 1
    print("Gitleaks passed.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
