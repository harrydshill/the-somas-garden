#!/usr/bin/env python3
"""Run a coursework Go agent against built-in policies with the game's worker."""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess


ROOT = Path(__file__).resolve().parents[2]
MAX_SOURCE_BYTES = 64 * 1024


def load_sources(entry, helpers):
    total = 0

    def read_source(path):
        nonlocal total
        if path.suffix != ".go" or path.is_symlink() or not path.is_file():
            raise ValueError(f"expected a regular Go source file: {path}")
        with path.open("rb") as source:
            data = source.read(MAX_SOURCE_BYTES - total + 1)
        total += len(data)
        if total > MAX_SOURCE_BYTES:
            raise ValueError("agent sources exceed 64 KiB combined")
        return data.decode("utf-8")

    payload = {"name": "Experiment", "source": read_source(entry)}
    if helpers:
        payload["files"] = [
            [path.name, read_source(path)]
            for path in sorted(helpers, key=lambda path: path.name)
        ]
    return payload


def team_name(directory, taken):
    """The name in team.json, or the folder's name, made unique."""
    name = directory.name
    try:
        name = json.loads((directory / "team.json").read_text("utf-8")).get("name") or name
    except (OSError, ValueError, AttributeError):
        pass
    name = str(name)[:60]
    unique, n = name, 2
    while unique in taken:
        unique, n = f"{name} {n}", n + 1
    return unique


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--strategy-dir", type=Path,
                        help="team directory with agent.go and its Go helpers")
    source.add_argument("--agent-file", type=Path, action="append",
                        help="entry source implementing Decide; repeat for helpers")
    source.add_argument("--league", type=Path, nargs="+", metavar="DIR",
                        help="two or more team directories to play against each other")
    parser.add_argument("args", nargs=argparse.REMAINDER,
                        help="experiment flags after --")
    options = parser.parse_args()
    def load_directory(directory):
        if directory.is_symlink() or not directory.is_dir():
            parser.error(f"expected a team directory: {directory}")
        entry = directory / "agent.go"
        return load_sources(entry, [path for path in directory.glob("*.go") if path != entry])

    try:
        if options.league is not None:
            teams = []
            for directory in options.league:
                team = load_directory(directory)
                team["name"] = team_name(directory, {t["name"] for t in teams})
                teams.append(team)
            payload = {"teams": teams}
        elif options.strategy_dir is not None:
            payload = load_directory(options.strategy_dir)
        else:
            entry, *helpers = options.agent_file
            payload = load_sources(entry, helpers)
    except (OSError, ValueError) as error:
        parser.error(str(error))

    configured = os.environ.get("GO_BINARY")
    local = ROOT / ".tools" / "go" / "bin" / ("go.exe" if os.name == "nt" else "go")
    go = shutil.which(configured) if configured else (str(local) if local.is_file() else shutil.which("go"))
    if not go:
        parser.error("install Go or set GO_BINARY to its executable")
    go = str(Path(go).resolve())
    args = options.args[1:] if options.args[:1] == ["--"] else options.args
    return subprocess.run(
        [go, "run", "./cmd/agenttest", *args],
        cwd=ROOT,
        env={**os.environ, "GO_BINARY": go},
        input=json.dumps(payload).encode("utf-8"),
    ).returncode


if __name__ == "__main__":
    raise SystemExit(main())
