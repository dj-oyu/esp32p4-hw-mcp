"""Reproduce v1.0 TRM format discrepancies with the selected P4 binutils."""

import json
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from esp32p4_hw_mcp import pie, toolchain
from esp32p4_hw_mcp.reference import TRM_SHA256


def main():
    status = toolchain.status()
    if not status["available"]:
        raise SystemExit(json.dumps(status))
    cases = [(row, pie.sample(row)) for row in pie.instructions().values()]
    rejected = []
    while cases:
        source = ".text\n.option norvc\n" + "\n".join(assembly for _, assembly in cases) + "\n"
        try:
            result = toolchain.assemble(status["assembler"], status["objdump"], source)
            break
        except ValueError as error:
            bad = {int(line) - 3: message for line, message in
                   re.findall(r"input\.s:(\d+): Error: ([^\n]+)", str(error))}
            if not bad or any(index not in range(len(cases)) for index in bad):
                raise
            for index, message in bad.items():
                row, assembly = cases[index]
                rejected.append({"name": row["name"], "assembly": assembly, "error": message})
            cases = [case for index, case in enumerate(cases) if index not in bad]
    else:
        raise RuntimeError("No TRM examples were accepted by binutils.")
    emitted = result["instructions"]
    assert len(emitted) == len(cases) and not result["relocations"]
    comparisons = []
    unresolved = []
    for (row, assembly), item in zip(cases, emitted):
        if item["mnemonic"].upper() != row["name"] or item["size_bytes"] != 4:
            unresolved.append({"name": row["name"], "assembly": assembly,
                               "disassembly": [item["mnemonic"], item["operands"]]})
            continue
        comparison = pie.compare_bits(row, item["operands"].split(","), int(item["word"], 16))
        if comparison["matches"] is not True:
            entry = {"name": row["name"], "page": row["format_page"], "assembly": assembly,
                     "assembler_word": item["word"], **comparison}
            (comparisons if comparison["matches"] is False else unresolved).append(entry)
    result = {"trm_sha256": TRM_SHA256, "binutils": status["version"], "arch": status["arch"],
              "method": "One generated operand tuple per TRM instruction, comparing defined bits only.",
              "total": len(pie.instructions()), "mismatches": comparisons, "rejected_samples": rejected,
              "unresolved_samples": unresolved, "matching_samples": len(cases) - len(comparisons) - len(unresolved)}
    path = ROOT / "esp32p4_hw_mcp/data/encoding_audit.json"
    path.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print({key: len(value) if isinstance(value, list) else value for key, value in result.items()})


if __name__ == "__main__":
    main()
