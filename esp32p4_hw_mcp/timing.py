"""Validate real ESP32-P4 PIE probe captures and calculate cycles per pair."""

import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import re

from .reference import cite

CASES = {
    "load_add_d1": ("ESP.VLD.128.IP", 1, 1, 582),
    "load_add_d2": ("ESP.VLD.128.IP", 2, 0, 582),
    "add_add_d1": ("ESP.VADD.S16", 1, 0, 354),
    "mul_add_d1": ("ESP.VMUL.S16", 1, 1, 409),
    "mul_add_d2": ("ESP.VMUL.S16", 2, 0, 409),
}
BEGIN = re.compile(r"P4PIE BEGIN schema=1 cpu_hz=(\d+) core=(\d+) rev=(\d+) pairs=64 samples=31 idf=(\S+) lanes=(ok|fail)\s*$")
SAMPLE = re.compile(r"P4PIE CASE (\w+) dep=([0-9,]+) ind=([0-9,]+)\s*$")
PAIRS = 64
SAMPLES = 31


def parse_capture(raw: bytes) -> dict:
    frame = None
    result = None
    for line in raw.decode("utf-8", errors="replace").splitlines():
        if match := BEGIN.search(line):
            hz, core, revision, idf, lanes = match.groups()
            frame = {"cpu_hz": int(hz), "core": int(core), "revision": int(revision), "idf": idf, "lanes_ok": lanes == "ok",
                     "samples": {}, "complete": False}
        elif frame is not None and (match := SAMPLE.search(line)):
            name, dep, ind = match.groups()
            if name not in CASES or name in frame["samples"]:
                frame = None
                continue
            try:
                dep = list(map(int, dep.split(",")))
                ind = list(map(int, ind.split(",")))
            except ValueError:
                frame = None
                continue
            if any(len(series) != SAMPLES or any(not PAIRS <= n < 2**32 for n in series)
                   for series in (dep, ind)):
                frame = None
                continue
            frame["samples"][name] = (dep, ind)
        elif frame is not None and line.rstrip().endswith("P4PIE FAIL lanes"):
            result, frame = frame, None
        elif frame is not None and line.rstrip().endswith("P4PIE END"):
            frame["complete"] = set(frame["samples"]) == set(CASES)
            result, frame = frame, None
    if result is None:
        raise ValueError("No complete ESP32-P4 PIE probe frame in capture.")
    if not result["lanes_ok"]:
        raise ValueError("PIE vector lane verification failed.")
    if not result["complete"] or not result["cpu_hz"]:
        raise ValueError("Incomplete probe frame or missing CPU clock metadata.")

    cases = []
    for name, (producer, distance, predicted, page) in CASES.items():
        dep, ind = result["samples"][name]
        dep_min, ind_min = min(dep), min(ind)
        stalls = (dep_min - ind_min) / PAIRS
        support = min(dep.count(dep_min), ind.count(ind_min))
        cases.append({
            "case": name, "producer": producer, "consumer": "ESP.VADD.S16", "distance": distance,
            "min_dependent_cycles": dep_min, "min_independent_cycles": ind_min,
            "dependent_samples": dep, "independent_samples": ind,
            "min_support": support, "predicted_stall_cycles_per_pair": predicted,
            "measured_stall_cycles_per_pair": stalls, "prediction_matches": abs(stalls - predicted) <= 0.25,
            "producer_citation": cite(page), "consumer_citation": cite(354), "rule_citation": cite(232),
        })
    anchors = [case for case in cases if case["case"] in ("load_add_d1", "add_add_d1", "load_add_d2")]
    valid = all(case["min_support"] >= 2 and case["prediction_matches"] for case in anchors)
    return {
        "target": "esp32p4", "valid": valid, "validity_rule": "Lane check, three TRM anchors within 0.25 cycles per pair, and two samples at each anchor minimum.",
        "capture_sha256": sha256(raw).hexdigest(), "idf": result["idf"], "cpu_hz": result["cpu_hz"],
        "core": result["core"], "revision": result["revision"], "pairs_per_sample": PAIRS, "samples_per_case": SAMPLES, "cases": cases,
    }


def measured_timing(instruction: str = "") -> dict:
    log = os.environ.get("ESP32P4_TIMING_LOG")
    if not log:
        return {"available": False, "instruction": instruction,
                "reason": "P4 timing measurements are unavailable. Set ESP32P4_TIMING_LOG to a hardware probe capture."}
    try:
        result = parse_capture(Path(log).expanduser().read_bytes())
    except (OSError, ValueError) as error:
        return {"available": False, "instruction": instruction, "reason": str(error)}
    query = instruction.strip().upper().removeprefix("ESP.")
    result["cases"] = [case for case in result["cases"] if not query or
                       any(query in case[key].removeprefix("ESP.") for key in ("producer", "consumer"))]
    return {"available": True, **result}


def main() -> int:
    parser = argparse.ArgumentParser(description="Validate a P4 PIE timing probe serial capture")
    parser.add_argument("capture", type=Path)
    args = parser.parse_args()
    try:
        result = parse_capture(args.capture.read_bytes())
    except (OSError, ValueError) as error:
        parser.exit(1, f"{error}\n")
    print(json.dumps(result, indent=2, ensure_ascii=False))
    return 0 if result["valid"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
