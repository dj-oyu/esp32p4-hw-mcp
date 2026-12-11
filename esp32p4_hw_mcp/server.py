"""ESP32-P4 hardware knowledge server (MCP over stdio)."""

import argparse
import json
import os
from pathlib import Path

from mcp.server.mcpserver import MCPServer

from . import corpus, pie, timing, toolchain
from .reference import BRIDGE_BASES, IDF_REG_BASE, TRM, cite, data

mcp = MCPServer(name="esp32p4-hw-mcp", version="0.1.0", instructions=(
    "ESP32-P4 reference for Xespv2p2, media blocks and MMIO. Cite the TRM page or binutils provenance. "
    "Use get_media_block for PPA, JPEG, H264, ISP, LCD_CAM, MIPI and media DMA."
))
DATA_DIR = Path(__file__).resolve().parent / "data"


def bounded(limit, ceiling=100):
    return max(1, min(limit, ceiling))


def cited(row):
    return {**{key: val for key, val in row.items() if key not in ("page", "last_page")},
            "citation": cite(row["page"], row.get("last_page"))}


def register_reply(row, include_base):
    result = cited(row)
    if row.get("detail_page"):
        result["detail_citation"] = cite(row["detail_page"])
    if include_base and row["group"] in BRIDGE_BASES:
        base, symbol = BRIDGE_BASES[row["group"]]
        result.update(base_address=f"{base:#010x}", bus_address=f'{base + int(row["offset"], 16):#010x}',
                      base_citation={**IDF_REG_BASE, "symbol": symbol})
    if include_base and row.get("base_target"):
        target = next((p for p in data()["peripherals"] if p["target"] == row["base_target"]), None)
        if target and target["consistent"]:
            low, high = int(target["low"], 16), int(target["high"], 16)
            address = low + int(row["offset"], 16)
            if address <= high:
                result.update(base_address=target["low"], bus_address=f"{address:#010x}",
                              base_citation=cite(target["page"]))
    return result


@mcp.tool()
def knowledge_routes(include_counts: bool = True) -> dict:
    """List P4 data sources, coverage and optional local dependencies."""
    info = {"target": "ESP32-P4", "extension": "Xespv2p2", "source": TRM,
            "routes": {"instructions": ["get_instruction", "list_instructions", "instruction_pipeline",
                                        "analyze_sequence", "instruction_encoding"],
                       "registers": ["get_register", "list_registers"],
                       "peripherals": ["list_peripherals"],
                       "media": ["list_media_blocks", "get_media_block"],
                       "binutils": ["check_asm", "decode_instruction", "toolchain_status", "manual_errata"],
                       "local_pdf": ["search_manual", "get_page"]},
            "local_pdf_configured": bool(os.environ.get("ESP32P4_TRM_PDF")),
            "timing_capture_configured": bool(os.environ.get("ESP32P4_TIMING_LOG"))}
    if include_counts:
        info["counts"] = {key: len(rows) for key, rows in data().items()}
    return info


@mcp.tool()
def get_instruction(name: str, include_manual_text: bool = False) -> dict:
    """Look up an Xespv2p2 instruction by mnemonic, with syntax, register stages and encoding fields."""
    row = pie.instruction(name)
    if not row:
        return {"found": False, "name": name, "citation": cite(236, 634)}
    result = cited(row)
    result["format"] = pie.encoding_fields(row)
    result["format_citation"] = cite(row["format_page"])
    result["schedule_citation"] = cite(row["schedule_page"])
    if include_manual_text:
        result["manual_text"] = corpus.instruction_text(row)
    return {"found": True, **result}


@mcp.tool()
def list_instructions(prefix: str = "", limit: int = 50, offset: int = 0) -> dict:
    """List PIE mnemonics by prefix. Offset and limit paginate the result in TRM order."""
    prefix = prefix.strip().upper()
    if prefix and not prefix.startswith("ESP"):
        prefix = "ESP." + prefix
    rows = [row for row in data()["instructions"] if row["name"].startswith(prefix)]
    start = max(0, offset)
    return {"total": len(rows), "offset": start, "instructions": [
        {"name": row["name"], "syntax": row["syntax"], "citation": cite(row["page"])}
        for row in rows[start:start + bounded(limit)]
    ]}


@mcp.tool()
def instruction_pipeline(name: str) -> dict:
    """Return read and write stage numbers from the P4 instruction schedule."""
    row = pie.instruction(name)
    if not row or not row.get("schedule"):
        return {"found": False, "name": name, "citation": cite(232, 234)}
    return {"found": True, "name": row["name"], "schedule": row["schedule"],
            "stage_names": pie.LEVEL, "citation": cite(row["schedule_page"])}


@mcp.tool()
def analyze_sequence(instructions: list[str], include_pairs: bool = True) -> dict:
    """Estimate straight-line RAW register stalls from P4 TRM §4.6.1 and per-instruction schedules."""
    if len(instructions) > 1000:
        return {"complete": False, "reason": "Provide up to 1000 assembly instructions."}
    result = pie.analyze(instructions)
    if not include_pairs:
        for step in result["instructions"]:
            step.pop("dependencies", None)
    return result


@mcp.tool()
def get_register(name: str, include_base_guess: bool = True, limit: int = 20) -> dict:
    """Find a PIE register, HP CSR or media MMIO register. A _REG suffix is optional."""
    query = name.strip().upper().removesuffix("_REG")
    if not query:
        return {"found": False, "registers": []}
    exact = []
    partial = []
    for row in data()["registers"]:
        names = [x.upper().removesuffix("_REG") for x in [row["name"], *row.get("aliases", [])]]
        if query in names:
            exact.append(row)
        elif any(query in alias for alias in names):
            partial.append(row)
    matches = exact or partial
    return {"found": bool(matches), "total": len(matches),
            "registers": [register_reply(row, include_base_guess) for row in matches[:bounded(limit)]]}


@mcp.tool()
def list_registers(prefix: str = "", chapter: int = 0, section: str = "", group: str = "",
                   limit: int = 50, offset: int = 0) -> dict:
    """List PIE, HP CSR and media registers by name prefix, TRM chapter, section, or hardware block."""
    group = group.strip().upper().replace("-", "_")
    matches = [row for row in data()["registers"]
               if row["name"].upper().startswith(prefix.strip().upper())
               and (not chapter or row["chapter"] == chapter)
               and (not section or row["section"] == section or row["section"].startswith(section + "."))
               and (not group or group in (row["group"], row.get("block")))]
    start = max(0, offset)
    return {"total": len(matches), "offset": start,
            "registers": [register_reply(row, True) for row in matches[start:start + bounded(limit)]]}


@mcp.tool()
def list_peripherals(target: str = "") -> dict:
    """List P4 module boundary addresses as printed in Table 9.3-2."""
    rows = [cited(row) for row in data()["peripherals"] if target.casefold().strip() in row["target"].casefold()]
    return {"total": len(rows), "peripherals": rows}


@mcp.tool()
def list_media_blocks() -> dict:
    """List PPA, codecs, ISP, camera, display and media DMA blocks with TRM chapters."""
    return {"blocks": [cited({key: value for key, value in row.items() if key != "sections"})
                       for row in data()["media"]]}


@mcp.tool()
def get_media_block(name: str, topic: str = "") -> dict:
    """Get media capabilities, address ranges and chapter sections. Topic filters section titles, for example SRM."""
    key = name.strip().upper().replace("-", "_").replace(".", "").replace(" ", "_")
    key = {"CSI": "MIPI_CSI", "DSI": "MIPI_DSI", "DMA2D": "2D_DMA", "LCD": "LCD_CAM",
           "H264_DMA": "H264", "CSI_BRIDGE": "ISP", "DSI_BRIDGE": "MIPI_DSI",
           "DSI_HOST": "MIPI_DSI"}.get(key, key)
    for row in data()["media"]:
        if row["name"] == key:
            registers = [r for r in data()["registers"] if r.get("block") == key]
            targets = {reg.get("base_target") for reg in registers}
            result = cited(row)
            result["sections"] = [cited(section) for section in row["sections"]
                                  if topic.strip().casefold() in section["title"].casefold()]
            result["peripherals"] = [cited(p) for p in data()["peripherals"] if p["target"] in targets]
            result["register_count"] = len(registers)
            result["register_group"] = key
            return {"found": True, **result}
    return {"found": False, "name": name, **list_media_blocks()}


@mcp.tool()
def search_manual(query: str, limit: int = 10, context_chars: int = 160) -> dict:
    """Search the local pinned TRM for all query terms, ranking exact phrases first."""
    return corpus.search(query, bounded(limit, 30), bounded(context_chars, 1000))


@mcp.tool()
def get_page(page: int) -> dict:
    """Read one printed page from the optional local TRM."""
    return corpus.page_reply(page)


@mcp.tool()
def toolchain_status() -> dict:
    """Report installed Espressif RISC-V binutils after a P4 PIE probe."""
    return toolchain.status()


@mcp.tool()
def check_asm(snippet: str, expected_words: list[str | int] | None = None) -> dict:
    """Assemble P4 instructions, with optional expected hexadecimal or numeric words."""
    try:
        expected = None if expected_words is None else [toolchain.word_value(word) for word in expected_words]
    except ValueError as error:
        return {"ok": False, "error": str(error)}
    result = toolchain.check(snippet)
    if result["ok"] and expected is not None:
        actual = [int(row["word"], 16) for row in result["instructions"]]
        result["matches_expected"] = None if result["relocations"] else actual == expected
    return result


@mcp.tool()
def decode_instruction(word: str | int) -> dict:
    """Disassemble one 16-bit or 32-bit RISC-V instruction word on the P4 architecture."""
    try:
        value = toolchain.word_value(word)
        if (value & 3 != 3 and value > 0xFFFF) or (value & 0x3F == 0x3F):
            raise ValueError("Expected one 16-bit or 32-bit RISC-V instruction word.")
    except ValueError as error:
        return {"ok": False, "error": str(error)}
    result = toolchain.check("", raw_word=value)
    if result["ok"]:
        decoded = result["instructions"]
        result["recognized"] = len(decoded) == 1 and not decoded[0]["mnemonic"].startswith(".")
        row = pie.instruction(decoded[0]["mnemonic"])
        if row:
            result["citation"] = cite(row["format_page"])
    return result


@mcp.tool()
def instruction_encoding(name: str, assembly: str | None = None) -> dict:
    """Compare TRM fixed and operand bits with binutils for a mnemonic and optional concrete assembly."""
    row = pie.instruction(name)
    if not row:
        return {"found": False, "name": name}
    line = assembly or pie.sample(row)
    result = {"found": True, "assembly": line, "syntax": row["syntax"],
              "fields": pie.encoding_fields(row), "citation": cite(row["format_page"])}
    checked = toolchain.check(line)
    result["assembler"] = checked
    if checked["ok"] and len(checked["instructions"]) == 1 and not checked["relocations"]:
        emitted = checked["instructions"][0]
        if emitted["size_bytes"] == 4 and emitted["mnemonic"].upper() == row["name"]:
            result["comparison"] = pie.compare_bits(row, emitted["operands"].split(","), int(emitted["word"], 16))
        else:
            result["reason"] = "Disassembly differs from the requested 32-bit mnemonic."
    return result


@mcp.tool()
def manual_errata(instruction: str = "") -> dict:
    """List reproduced instruction-format discrepancies and inconsistent P4 TRM address ranges."""
    path = DATA_DIR / "encoding_audit.json"
    audit = json.loads(path.read_text(encoding="utf-8"))
    query = instruction.strip().upper().removeprefix("ESP.")
    mismatches = [row for row in audit["mismatches"] if query in row["name"].removeprefix("ESP.")]
    schedule_conflicts = []
    for row in pie.instructions().values():
        if query not in row["name"].removeprefix("ESP."):
            continue
        operands = pie.syntax_operands(row)
        unbound = [operand for operand in row["schedule"]
                   if pie.REGISTER.fullmatch(operand) and operand not in operands]
        if unbound:
            schedule_conflicts.append({"name": row["name"], "schedule_operands_missing_from_syntax": unbound,
                                       "citation": cite(row["schedule_page"])})
    overview = {key: val for key, val in audit.items() if not isinstance(val, list)}
    overview.update({key: len(val) for key, val in audit.items() if isinstance(val, list)})
    return {"instruction_mismatches": [cited(row) for row in mismatches], "audit": overview,
            "schedule_conflicts": schedule_conflicts,
            "address_ranges": [] if query else [cited(row) for row in data()["peripherals"] if not row["consistent"]]}


@mcp.tool()
def measured_timing(instruction: str = "") -> dict:
    """Report the availability of P4 hardware cycle measurements."""
    return timing.measured_timing(instruction)


@mcp.tool()
def example_measured_semantics(instruction: str = "") -> dict:
    """Report the availability of P4 hardware semantics measurements."""
    return {"available": False, "instruction": instruction, "reason": "P4 hardware semantics measurements are unavailable."}


@mcp.tool()
def measured_costs(section: str = "", query: str = "") -> dict:
    """Report the availability of P4 hardware cost measurements."""
    return {"available": False, "section": section, "query": query, "reason": "P4 hardware cost measurements are unavailable."}


@mcp.tool()
def pie_cost_estimate(blocks: int, instructions_per_block: float, stores_per_block: float = 0,
                      stalls_per_block: float = 0, runs: int = 1, cycles_outside_loop_per_run: float = 0,
                      divisions_in_row_setup: float = 0) -> dict:
    """Report the availability of the calibrated P4 cost estimate."""
    return {"available": False, "reason": "P4 calibration is unavailable. Use analyze_sequence for TRM data stalls."}


@mcp.resource("esp32p4://registry")
def registry_resource() -> str:
    return json.dumps(knowledge_routes())


@mcp.resource("esp32p4://docs/sources")
def sources_resource() -> str:
    return json.dumps({"trm": TRM, "esp_idf_register_bases": IDF_REG_BASE})


@mcp.resource("esp32p4://media/blocks")
def media_resource() -> str:
    return json.dumps(list_media_blocks())


@mcp.resource("esp32p4://trm/pie-hazards")
def hazards_resource() -> str:
    return json.dumps({
        "data": {"cycles_between_issues": "max(producer_def - consumer_use + 1, 0)",
                 "citation": cite(232, 233)},
        "resource": {"example": "Consecutive vector multiplications can contend for the same multipliers.",
                     "citation": cite(233)},
        "control": {"taken_branch_redirect_cycles": 2, "citation": cite(234)},
    })


def main():
    parser = argparse.ArgumentParser(description="ESP32-P4 hardware knowledge MCP server")
    operation = parser.add_mutually_exclusive_group()
    operation.add_argument("--version", action="version", version="%(prog)s 0.1.0")
    operation.add_argument("--registry", action="store_true", help="Show knowledge routes as JSON")
    operation.add_argument("--list", action="store_true", help="List MCP tool names")
    operation.add_argument("--paths", action="store_true", help="Show data paths and binutils settings")
    args = parser.parse_args()
    if args.list:
        import asyncio

        for tool in asyncio.run(mcp.list_tools()):
            print(tool.name)
    elif args.registry:
        print(json.dumps(knowledge_routes(), ensure_ascii=False, indent=2))
    elif args.paths:
        print(json.dumps({"data": str(DATA_DIR), "pdf": os.environ.get("ESP32P4_TRM_PDF"),
                          "toolchain": toolchain.status()}, ensure_ascii=False, indent=2))
    else:
        mcp.run(transport="stdio")


if __name__ == "__main__":
    main()
