"""Instruction lookup, encoding fields and the TRM's register-dependency model."""

from functools import lru_cache
import re

from .reference import cite, data

GPR = {name: i for i, name in enumerate(
    "zero ra sp gp tp t0 t1 t2 s0 s1 a0 a1 a2 a3 a4 a5 a6 a7 s2 s3 s4 s5 s6 s7 s8 s9 s10 s11 t3 t4 t5 t6".split()
)}
GPR["fp"] = 8
GPR.update({f"x{i}": i for i in range(32)})
ROUNDING = {"rdn": 0, "rup": 1, "raz": 2, "rtz": 3, "rne": 6, "dyn": 7}
LEVEL = {0: "D", 1: "E", 2: "M", 3: "W"}
FIELD = re.compile(r"(\w+)\[(\d+)(?::(\d+))?\]")
REGISTER = re.compile(r"q[uvxywz]|r(?:s\d+|sd|d)")


@lru_cache(maxsize=1)
def instructions():
    return {row["name"]: row for row in data()["instructions"]}


def instruction(name):
    key = name.strip().upper()
    return instructions().get(key) or instructions().get("ESP." + key)


def split_asm(line):
    parts = line.split("#", 1)[0].split("//", 1)[0].strip().split(maxsplit=1)
    if not parts:
        return "", []
    opcode, *rest = parts
    return opcode, [field.strip().lower() for field in rest[0].split(",")] if rest else []


def syntax_operands(row):
    return split_asm(row["syntax"])[1]


def encoding_fields(row):
    high = 31
    fields = []
    for field, width in row["format"]:
        fields.append({"msb": high, "lsb": high - width + 1, "field": field})
        high -= width
    return fields


def sample(row):
    values = []
    for operand in syntax_operands(row):
        if operand.startswith("q"):
            value = f"q{sum(v.startswith('q') for v in values)}"
        elif operand in ("rs0", "rs1", "rs2", "rd", "rsd"):
            value = {"rs0": "a3", "rs1": "a0", "rs2": "a1", "rd": "a2", "rsd": "a2"}[operand]
        else:
            value = {"sat": "sat", "rm": "dyn"}.get(operand, "0")
        values.append(value)
    return " ".join(filter(None, (row["name"].lower(), ", ".join(values))))


def register_value(token):
    if token in GPR:
        return f"x{GPR[token]}"
    if re.fullmatch(r"q[0-7]", token):
        return token
    return None


def operand_values(row, operands):
    values = {}
    for key, token in zip(syntax_operands(row), operands):
        try:
            if token in GPR:
                value = GPR[token]
            elif re.fullmatch(r"q[0-7]", token):
                value = int(token[1])
            elif key == "sat":
                value = {"sat": 1, "trunc": 0}[token]
            elif key == "rm":
                value = ROUNDING[token]
            else:
                value = int(token, 0)
            if key.startswith("imm"):
                step = row.get("immediates", {}).get(key, {}).get("step", int(key[3:]))
                if value % step:
                    continue
                value //= step
            values[key] = value
        except (KeyError, ValueError):
            continue
    return values


def compare_bits(row, operands, actual):
    values = operand_values(row, operands)
    expected = mask = 0
    unresolved = set()
    for item in encoding_fields(row):
        field, low, high = item["field"], item["lsb"], item["msb"]
        width = high - low + 1
        variable = FIELD.fullmatch(field)
        if variable:
            name, msb, lsb = variable.groups()
            if name.lower() not in values:
                unresolved.add(name)
                continue
            value = values[name.lower()] >> int(lsb or msb)
            bits = (1 << width) - 1
        else:
            field = field.upper().replace("×", "X")
            value = int(field.replace("X", "0"), 2)
            bits = int("".join("0" if c == "X" else "1" for c in field), 2)
        expected |= (value & bits) << low
        mask |= bits << low
    differing = (expected ^ actual) & mask
    return {"known_mask": f"0x{mask:08x}", "manual_word_with_unknown_bits_zero": f"0x{expected:08x}",
            "different_bits": [i for i in range(31, -1, -1) if differing & (1 << i)],
            "unresolved_fields": sorted(unresolved),
            "matches": False if differing else (None if unresolved else True)}


def analyze(sequence):
    writers = {}
    output = []
    issue = 0
    incomplete = False
    for index, line in enumerate(sequence):
        opcode, operands = split_asm(line)
        if not opcode:
            continue
        row = instruction(opcode)
        stages = row.get("schedule") if row else None
        pending = []
        reads = []
        writes = []
        bindings = dict(zip(syntax_operands(row), operands)) if row else {}
        if stages and len(operands) <= len(syntax_operands(row)):
            for operand, access in stages.items():
                key = operand.lower()
                if REGISTER.fullmatch(key):
                    token = bindings.get(key, "")
                    reg = register_value(token)
                    if not reg or (key.startswith("q") != reg.startswith("q")):
                        pending.append(operand)
                        continue
                else:
                    reg = "SAR_BYTE" if operand == "SAR_BYTES" else operand
                if access["use"] is not None:
                    reads.append((reg, access["use"]))
                if access["def"] is not None:
                    writes.append((reg, access["def"]))
        else:
            pending.append("instruction schedule")
        if pending:
            incomplete = True
            output.append({"index": index, "assembly": line, "unresolved": pending, "stall_cycles": None})
            writers.clear()
            issue += 1
            continue

        dependencies = []
        for register, use in reads:
            if register in writers:
                previous_index, previous_issue, define = writers[register]
                wait = max(0, previous_issue + max(define - use + 1, 0) - issue)
                dependencies.append({"register": register, "producer": previous_index,
                                     "use": use, "def": define, "stall_cycles_at_earliest_issue": wait})
        stalls = max((dep["stall_cycles_at_earliest_issue"] for dep in dependencies), default=0)
        issue += stalls
        output.append({"index": index, "assembly": line, "issue_cycle": None if incomplete else issue,
                       "stall_cycles": stalls, "dependencies": dependencies,
                       "citation": cite(row["schedule_page"])})
        for register, define in writes:
            writers[register] = (index, issue, define)
        issue += 1
    return {"complete": not incomplete, "instructions": output,
            "data_stall_cycles": None if incomplete else sum(x["stall_cycles"] for x in output),
            "unmodeled": ["resource conflicts", "control hazards", "memory-system latency"],
            "citation": cite(232, 234)}
