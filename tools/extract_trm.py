"""Extract factual indexes from the pinned ESP32-P4 TRM. Run with the corpus extra."""

from collections import Counter
import json
from pathlib import Path
import re
import sys

import pymupdf

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from esp32p4_hw_mcp.reference import validate_pdf


def read_instructions(pdf):
    instructions = []
    for index in range(236, 634):
        text = "\n".join(
            line for line in pdf[index].get_text(sort=True).splitlines()
            if not line.lstrip().startswith(("Chapter 4", "Espressif Systems", "Submit Documentation Feedback"))
        )
        heading = re.search(r"^4\.7\.2\.(\d+)\s+(ESP\.[^\n]+)", text, re.M)
        if heading:
            number, name = heading.groups()
            assert int(number) == len(instructions) + 1, (index + 1, number, name)
            if instructions:
                instructions[-1]["text"] += text[:heading.start()] + "\n"
            instructions.append({"name": name.strip(), "page": index + 1, "text": ""})
            text = text[heading.start():]
        instructions[-1]["text"] += text + "\f\n"
    for row in instructions:
        source = row.pop("text")
        text = source.replace("\f", "")
        syntax = re.search(r"^Syntax\s*\n+(\s*ESP\.[^\n]+)", text, re.M)
        if syntax:
            row["syntax"] = re.sub(r"\s*,\s*", ", ", " ".join(syntax[1].split()))
        schedule = re.search(r"^(?:Schedule\s*\n\s*)?[ \t]*Operands\s+Use\s+Def\s*\n(.*?)^Format", text, re.M | re.S)
        if schedule:
            stages = {}
            for line in schedule[1].splitlines():
                match = re.fullmatch(r"\s*(.*?)\s+([0-3-])\s+([0-3-])\s*", line)
                if match:
                    operand, use, define = match.groups()
                    stages[operand] = {
                        "use": None if use == "-" else int(use),
                        "def": None if define == "-" else int(define),
                    }
            if stages:
                row["schedule"] = stages
        figure = re.search(r"^Format\s*\n(.*?)^\s*Figure\s+4\.7-\d+\.", text, re.M | re.S)
        if figure:
            lines = [line.split() for line in figure[1].splitlines() if line.strip()]
            if len(lines) == 3:
                _, fields, widths = lines
                if len(fields) == len(widths) and all(w.isdecimal() for w in widths):
                    widths = list(map(int, widths))
                    if sum(widths) == 32:
                        fields = list(zip(fields, widths))
                        if all(valid_field(field, width) for field, width in fields):
                            row["format"] = fields
        immediates = {}
        for field, low, high, step in re.findall(
            r"(imm\d*)\s+starts at\s+(-?\d+),\s+ends at\s+(-?\d+),\s+"
            r"(?:with a step of|and steps (?:by|in increments of))\s+(\d+)",
            text, re.I,
        ):
            field = field.lower()
            if field == "imm":
                parts = re.findall(r"\bimm\d+\b", row.get("syntax", ""))
                if len(parts) != 1:
                    continue
                field = parts[0]
            immediates[field] = {"min": int(low), "max": int(high), "step": int(step)}
        if immediates:
            row["immediates"] = immediates
        for key, label in (("schedule", "Operands"), ("format", "Figure 4.7-")):
            if key in row:
                row[f"{key}_page"] = row["page"] + source[:source.index(label)].count("\f")
        row["last_page"] = row["page"]
    for row, next_row in zip(instructions, instructions[1:]):
        row["last_page"] = max(next_row["page"] - 1, row.get("format_page", 0),
                               row.get("schedule_page", 0))
    instructions[-1]["last_page"] = 634
    return instructions


def valid_field(field, width):
    field = field.replace("×", "X")
    if re.fullmatch(r"[01Xx]+", field):
        return len(field) == width
    match = re.fullmatch(r"\w+\[(\d+)(?::(\d+))?\]", field)
    return bool(match and int(match[1]) - int(match[2] or match[1]) + 1 == width)


def read_registers(pdf):
    registers = []
    for page in range(73, 77):
        for line in pdf[page - 1].get_text(sort=True).splitlines():
            match = re.fullmatch(r"\s*(\w+)(?:\s+\(n: [\d-]+\))?\s+.*?\s+(0x[0-9A-Fa-f]+(?:\+0x1\*n)?)\s+(RO|R/O|R/W|WO|W/O)\s*", line)
            if match:
                name, address, access = match.groups()
                registers.append({"name": name, "address": address, "access": access,
                                  "chapter": 2, "section": "2.5.1", "group": "CSR", "page": page})
    for name, width, quantity, page in (
        ("AR", 32, 16, 215), ("QR", 128, 8, 215), ("SAR", 6, 1, 214),
        ("SAR_BYTE", 4, 1, 214), ("XACC", 40, 1, 214), ("QACC_H", 256, 1, 215),
        ("QACC_L", 256, 1, 215), ("FFT_BIT_WIDTH", 4, 1, 215), ("UA_STATE", 128, 1, 215),
        ("CFG", 32, 1, 217),
    ):
        registers.append({"name": name, "bits": width, "quantity": quantity, "access": "R/W",
                          "chapter": 4, "section": "4.4.1", "group": "PIE", "page": page})
    registers.append({"name": "PERF", "bits": 32, "access": "R/W", "chapter": 4,
                      "section": "4.7.2", "group": "PIE", "page": 498, "detail_page": 505})
    details = {
        "mext_ill_reg": {"aliases": ["mext_ill"], "detail_page": 106, "fields": {"PIE_ILL": [2, 2]}},
        "mext_pie_status": {"detail_page": 107, "fields": {"STATE": [1, 0]},
                           "state_values": ["OFF", "INITIAL", "CLEAN", "DIRTY"]},
        "AR": {"riscv_indices": [*range(8, 16), *range(24, 32)]},
        "QR": {"aliases": [f"q{i}" for i in range(8)]},
        "CFG": {"fields": {"mis_st": [0, 0], "mis_ld": [1, 1], "vxsat": [2, 2],
                           "rm_exc": [3, 3], "vxrm": [7, 4], "vxsat_en": [8, 8]}},
    }
    for row in registers:
        row.update(details.get(row["name"], {}))
    return registers


def read_peripherals(pdf):
    rows = []
    for page in range(914, 918):
        for line in pdf[page - 1].get_text(sort=True).splitlines():
            match = re.fullmatch(r"\s*(.*?)\s+(0x[0-9A-F]{4}_[0-9A-F]{4})\s+(0x[0-9A-F]{4}_[0-9A-F]{4})(?:\s+(\d+))?\s*", line)
            if not match or match[1] == "Reserved":
                continue
            name, low, high, size = match.groups()
            size = int(size) if size else None
            if name.endswith("(LP PERI-"):
                name = "LP Peripheral Clock and Reset (LP PERI-CLKRST)"
            if name.endswith("(HP2LP_PERI_"):
                name = "HP2LP Peripheral Permission (HP2LP_PERI_PMS)"
            rows.append({"target": " ".join(name.split()), "low": low.replace("_", ""),
                         "high": high.replace("_", ""), "size_kb": size, "page": page,
                         "consistent": size is None or int(high, 16) - int(low, 16) + 1 == size * 1024})
    return rows



# Last summary page can also contain the start of the next subsection.
MEDIA = {
    "VDMA": (7, 796, 800, "AXI DMA for memory and peripheral transfers, including ISP and DSI."),
    "2D_DMA": (8, 851, 858, "Image DMA used by PPA and JPEG, with macroblock reordering and color-space conversion."),
    "JPEG": (38, 2116, 2117, "Baseline JPEG encoding and decoding. Pixel and bitstream transfers use 2D-DMA."),
    "ISP": (39, 2162, 2168, "Image processing for DVP, MIPI CSI or memory input, with VDMA for memory output."),
    "PPA": (40, 2270, 2272, "Scaling, rotation, mirroring, alpha blending and image fill. Image blocks are transferred by 2D-DMA."),
    "LCD_CAM": (41, 2316, 2317, "Parallel LCD output and DVP camera input with GDMA."),
    "H264": (42, 2362, 2373, "H.264 video compression with a dedicated DMA and GOP and dual-stream modes."),
    "MIPI_CSI": (43, 2608, 2610, "CSI-2 camera input through an RX D-PHY with two data lanes."),
    "MIPI_DSI": (44, 2664, 2668, "Serial display output using a DSI bridge, host and D-PHY. VDMA feeds image data from memory."),
}
BASE_TARGETS = {
    "VDMA": "VDMA Controller", "2D_DMA": "2D-DMA Controller", "JPEG": "JPEG Codec",
    "ISP": "Image Signal Processor (ISP)", "PPA": "Pixel-Processing Accelerator (PPA)",
    "LCD_CAM": "LCD and Camera Controller (LCD_CAM)", "H264": "H264 Encoder",
    "H264_DMA": "H264 DMA", "MIPI_CSI": "CSI Host", "DSI_HOST": "DSI Host",
}


def read_media(pdf):
    toc = pdf.get_toc()
    domains = []
    rows = []
    for block, (chapter, start, detail, purpose) in MEDIA.items():
        entries = [(title, page) for level, title, page in toc
                   if level in (2, 3, 4) and re.match(rf"^{chapter}(?:[. ]|$)", title)]
        title, overview = entries[0]
        end = next(page - 1 for level, _, page in toc if level <= 2 and page > overview)
        domains.append({"name": block, "title": title.partition(" ")[2], "purpose": purpose,
                        "page": overview, "last_page": end,
                        "sections": [{"title": title, "page": page} for title, page in entries[1:]]})
        detail_pages = {}
        for n in range(detail, end + 1):
            for name, offset in re.findall(
                rf"Register {chapter}\.\d+\.\s+([A-Za-z][A-Za-z0-9_]+)\s*\((0x[0-9A-Fa-f]+)\)",
                pdf[n - 1].get_text(sort=True),
            ):
                detail_pages.setdefault((name.upper(), int(offset, 16)), n)
        for n in range(start, detail):
            text = pdf[n - 1].get_text()
            for match in re.finditer(
                r"^([A-Za-z][\w]*_REG)\s*\n(?:(?!^[A-Za-z][\w]*_REG\s*$).)*?"
                r"(0x[0-9A-Fa-f]{4,8})\s+"
                r"(varies|[A-Z]{1,5}(?:/\s*[A-Z]{1,5})*)[ \t]*(?=\n|$)",
                text, re.M | re.S | re.ASCII,
            ):
                name, offset, access = match.groups()
                if name == "THRD_REG" and block == "MIPI_DSI":
                    previous_line = text[:match.start()].rstrip().splitlines()[-1].strip()
                    if previous_line.startswith("DSI_BRG_"):
                        name = previous_line + name
                group = block
                if name.startswith("CSI_BRIG"):
                    group = "CSI_BRIDGE"
                elif name.startswith("DSI_BRG"):
                    group = "DSI_BRIDGE"
                elif name.startswith("DSI_HOST"):
                    group = "DSI_HOST"
                elif block == "H264" and match.start() >= (
                    text.find("H264 DMA Register Summary") if "H264 DMA Register Summary" in text else
                    (0 if n > 2364 else len(text))
                ):
                    group = "H264_DMA"
                subsections = {"ISP": "39.8.1", "CSI_BRIDGE": "39.8.2", "H264": "42.8.1",
                               "H264_DMA": "42.8.2", "DSI_BRIDGE": "44.7.1", "DSI_HOST": "44.7.2"}
                section = subsections.get(group) or next(
                    title.split()[0] for title, page in entries if page == start and "Register Summary" in title
                )
                row = {"name": name, "offset": offset.upper().replace("0X", "0x"),
                       "access": "".join(access.split()), "chapter": chapter, "section": section,
                       "group": group, "block": block, "page": n}
                if group in BASE_TARGETS:
                    row["base_target"] = BASE_TARGETS[group]
                detail_page = detail_pages.get((name.upper(), int(offset, 16)))
                if detail_page:
                    row["detail_page"] = detail_page
                rows.append(row)
    return domains, rows


def main():
    path = Path(sys.argv[1])
    validate_pdf(path)
    with pymupdf.open(path) as pdf:
        instructions = read_instructions(pdf)
        names = Counter(row["name"] for row in instructions)
        print(len(instructions), {key: sum(key in row for row in instructions)
                                 for key in ("syntax", "schedule", "format")})
        print("Duplicate names:", [name for name, count in names.items() if count > 1])
        print("Missing format:", [(r["name"], r["page"]) for r in instructions if "format" not in r])
        media, media_registers = read_media(pdf)
        print("Media registers:", Counter(row["group"] for row in media_registers))
        data = {"instructions": instructions, "registers": read_registers(pdf) + media_registers,
                "peripherals": read_peripherals(pdf), "media": media}
        sections = []
        for key, rows in data.items():
            records = ",\n".join("    " + json.dumps(row, ensure_ascii=False) for row in rows)
            sections.append(f'  "{key}": [\n{records}\n  ]')
        payload = "{\n" + ",\n".join(sections) + "\n}\n"
        (ROOT / "esp32p4_hw_mcp/data/trm.json").write_text(payload, encoding="utf-8")


if __name__ == "__main__":
    main()
