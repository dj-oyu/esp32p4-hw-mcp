"""Drive P4 binutils using instruction-only input and temporary ELF files."""

from functools import lru_cache
import os
from pathlib import Path
import re
import shutil
import subprocess
from tempfile import TemporaryDirectory

PREFIX = "riscv32-esp-elf-"
ARCH = "rv32imafc_zicsr_zifencei_xespv2p2_xesploop1p0"
PROBE = "esp.vadd.s16 q0, q1, q2"
LINE = re.compile(r"(?:(?:[A-Za-z_][A-Za-z0-9_]*|[0-9]+):\s*)?"
                  r"(?:[A-Za-z][A-Za-z0-9_.]*(?:[ \t]+[A-Za-z0-9_,.()+% \t+-]+)?)?")
DISASSEMBLY = re.compile(r"^\s*([0-9a-f]+):\s+([0-9a-f]{4}|[0-9a-f]{8})\s+(.*)$", re.M)
RELOCATION = re.compile(r"^\s*[0-9a-f]+:\s+R_RISCV_\S+\s+\S+", re.M)


def tool_path(directory, tool):
    return shutil.which(PREFIX + tool, path=str(directory))


def run(program, *args, cwd=None):
    result = subprocess.run([program, *args], cwd=cwd, capture_output=True,
                            text=True, errors="replace", timeout=10, check=False)
    if result.returncode:
        raise ValueError((result.stderr or result.stdout).strip()[:12000])
    return result.stdout


def assemble(assembler, objdump, source):
    with TemporaryDirectory(prefix="esp32p4-mcp-") as directory:
        Path(directory, "input.s").write_text(source, encoding="ascii")
        run(assembler, "-march=" + ARCH, "-mabi=ilp32f", "-o", "input.o", "input.s", cwd=directory)
        listing = run(objdump, "-dr", "-M", "no-aliases,numeric", "input.o", cwd=directory)
    words = []
    for address, word, line in DISASSEMBLY.findall(listing):
        mnemonic, _, operands = line.partition("\t") if "\t" in line else line.partition(" ")
        words.append({"offset": int(address, 16), "word": "0x" + word, "size_bytes": len(word) // 2,
                      "mnemonic": mnemonic, "operands": operands.strip()})
    relocations = RELOCATION.findall(listing)
    return {"instructions": words, "relocations": [item.strip() for item in relocations]}


@lru_cache(maxsize=1)
def status():
    override = os.environ.get("ESP32P4_TOOLCHAIN_BIN")
    if override:
        candidates = [Path(override).expanduser()]
    else:
        candidates = [Path(x.strip('"')) for x in os.get_exec_path() if x]
        for root in dict.fromkeys(filter(None, (
            os.environ.get("IDF_TOOLS_PATH"), str(Path.home() / ".espressif"),
            r"C:\Espressif" if os.name == "nt" else None
        ))):
            versions = Path(root) / "tools/riscv32-esp-elf"
            candidates.extend(sorted(versions.glob("*/riscv32-esp-elf/bin"), reverse=True))
    errors = []
    for directory in dict.fromkeys(candidates):
        assembler, objdump = tool_path(directory, "as"), tool_path(directory, "objdump")
        if not assembler or not objdump:
            continue
        try:
            version = run(assembler, "--version").splitlines()[0]
            probe = assemble(assembler, objdump, PROBE)["instructions"]
            if len(probe) != 1 or probe[0]["mnemonic"] != "esp.vadd.s16":
                raise ValueError("objdump did not recognize the Xespv2p2 probe instruction")
            return {"available": True, "assembler": assembler, "objdump": objdump,
                    "version": version, "arch": ARCH}
        except (ValueError, OSError, subprocess.TimeoutExpired) as error:
            errors.append({"directory": str(directory), "error": str(error)})
    return {"available": False, "arch": ARCH, "errors": errors,
            "hint": "Install Espressif's ESP32-P4 toolchain through ESP-IDF or set ESP32P4_TOOLCHAIN_BIN."}


def clean(source):
    if len(source) > 16000:
        raise ValueError("Assembly is limited to 16000 characters.")
    instructions = []
    for line in source.splitlines():
        line = line.split("#", 1)[0].split("//", 1)[0].strip()
        if not LINE.fullmatch(line) or not line.isascii():
            raise ValueError("Use instructions and plain labels. Assembler directives and macros are unsupported.")
        instructions.append(line)
    return "\n".join(instructions)


def check(snippet, *, raw_word=None):
    tools = status()
    if not tools["available"]:
        return {"ok": False, "error": "ESP32-P4 binutils unavailable", "toolchain": tools}
    try:
        source = clean(snippet)
        if raw_word is not None:
            width = 4 if raw_word & 3 == 3 else 2
            source = f".insn {width}, {raw_word:#x}"
        result = assemble(tools["assembler"], tools["objdump"], ".text\n" + source + "\n")
    except (ValueError, OSError, subprocess.TimeoutExpired) as error:
        return {"ok": False, "error": str(error), "toolchain": tools}
    return {"ok": bool(result["instructions"]), **result, "toolchain": tools}


def word_value(word):
    if isinstance(word, bool):
        raise ValueError("Expected a 16-bit or 32-bit instruction word.")
    value = word if isinstance(word, int) else int(word, 16)
    if not 0 <= value <= 0xFFFFFFFF:
        raise ValueError("Instruction word is outside the unsigned 32-bit range.")
    return value
