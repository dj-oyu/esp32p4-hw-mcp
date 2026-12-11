"""Exercise the installed P4 console entry point over MCP stdio."""

import asyncio
import json
import os
import sys

from mcp.client.session import ClientSession
from mcp.client.stdio import StdioServerParameters, stdio_client

from esp32p4_hw_mcp.timing import CASES, parse_capture


def check_capture_parser():
    header = "P4PIE BEGIN schema=1 cpu_hz=360000000 core=0 rev=301 pairs=64 samples=31 idf=test lanes=ok"
    rows = []
    for name, (_, _, expected, _) in CASES.items():
        dep = ",".join([str(136 + 64 * expected)] * 30 + ["500"])
        ind = ",".join(["136"] * 31)
        rows.append(f"P4PIE CASE {name} dep={dep} ind={ind}")
    fixture = "\n".join([header, *rows, "P4PIE END"]).encode()
    valid = parse_capture(fixture)
    assert valid["valid"] and valid["cases"][0]["measured_stall_cycles_per_pair"] == 1.0
    inconsistent = parse_capture(fixture.replace(rows[0].encode(), rows[0].replace("200", "136").encode()))
    assert not inconsistent["valid"]
    try:
        parse_capture(fixture.replace(b"P4PIE END", b""))
    except ValueError:
        pass
    else:
        raise AssertionError("A partial serial capture was accepted.")


async def main():
    binary = os.environ.get("ESP32P4_MCP_TEST_BIN")
    params = StdioServerParameters(
        command=binary or sys.executable,
        args=[] if binary else ["-m", "esp32p4_hw_mcp.server"],
        env=dict(os.environ),
    )
    async with stdio_client(params) as (reader, writer), ClientSession(reader, writer) as session:
        info = await session.initialize()
        assert info.server_info.name == "esp32p4-hw-mcp"
        assert len((await session.list_tools()).tools) == 21
        assert len((await session.list_resources()).resources) == 4

        async def call(tool, **args):
            result = await session.call_tool(tool, args)
            assert not result.is_error, result
            body = result.structured_content or json.loads(result.content[0].text)
            return body.get("result", body)

        routes = await call("knowledge_routes")
        assert routes["counts"]["instructions"] == 355
        assert routes["counts"]["media"] == 9
        assert routes["counts"]["registers"] > 1000
        load = await call("get_instruction", name="vld.128.ip")
        assert load["citation"]["page"] == 582 and load["immediates"]["imm16"]["min"] == -2048
        assert not (await call("get_instruction", name="ee.vld.128.ip"))["found"]
        pipe = await call("instruction_pipeline", name="ESP.VSRD.8")
        assert pipe["citation"]["page"] == 627 and pipe["schedule"]["qu"]["def"] == 1
        raw = await call("analyze_sequence", instructions=["esp.vld.128.ip q0, x10, 16",
                                                           "esp.vadd.s16 q2, q0, q1"])
        assert raw["data_stall_cycles"] == 1 and raw["instructions"][1]["issue_cycle"] == 2
        missing = await call("analyze_sequence", instructions=["nop", "esp.vadd.s16 q2,q0,q1"])
        assert not missing["complete"] and missing["data_stall_cycles"] is None
        assert (await call("get_register", name="mext_pie_status"))["registers"][0]["address"] == "0x7F2"
        ppa = await call("get_media_block", name="PPA", topic="SRM")
        assert ppa["found"] and {s["citation"]["page"] for s in ppa["sections"]} == {2262, 2266}
        reg = (await call("get_register", name="PPA_SRM_COLOR_MODE"))["registers"][0]
        assert reg["offset"] == "0x0020" and reg["bus_address"] == "0x50087020"
        assert reg["detail_citation"]["page"] == 2275
        jpeg = (await call("get_register", name="JPEG_CONFIG_REG"))["registers"][0]
        assert jpeg["bus_address"] == "0x50086000" and jpeg["citation"]["page"] == 2116
        assert len((await call("list_registers", chapter=42, group="H264_DMA", limit=2))["registers"]) == 2
        dma2d = (await call("get_register", name="DMA2D_OUT_CONF0_CH0_REG"))["registers"][0]
        assert dma2d["bus_address"] == "0x50088000" and dma2d["citation"]["page"] == 851
        dsi = (await call("get_register", name="DSI_BRG_CLK_EN_REG"))["registers"][0]
        assert dsi["bus_address"] == "0x500a0800" and dsi["base_citation"]["symbol"] == "DR_REG_DSI_BRG_BASE"
        assert not (await call("measured_timing"))["available"]
        audit = await call("manual_errata")
        assert audit["audit"]["matching_samples"] == 355 and len(audit["address_ranges"]) == 2

        binutils = await call("toolchain_status")
        if binutils["available"]:
            encoding = await call("instruction_encoding", name="ESP.VADD.S16")
            assert encoding["comparison"]["matches"] and encoding["assembler"]["instructions"][0]["word"] == "0x2a87231b"
            check = await call("check_asm", snippet="esp.vld.128.ip q0, a0, 16", expected_words=["0311009f"])
            assert check["matches_expected"]
            decode = await call("decode_instruction", word="0x2a87231b")
            assert decode["recognized"] and decode["instructions"][0]["mnemonic"] == "esp.vadd.s16"
            assert (await call("decode_instruction", word="00000013"))["instructions"][0]["size_bytes"] == 4
            assert not (await call("check_asm", snippet='.include "invalid.s"'))["ok"]
        else:
            print("Skipped live encoding checks (P4 binutils unavailable).")

        page = await call("get_page", page=2270)
        if os.environ.get("ESP32P4_TRM_PDF") or os.environ.get("ESP32P4_TRM_CORPUS"):
            assert page["found"] and "PPA_SRM_COLOR_MODE_REG" in page["text"]
            query = await call("search_manual", query="PPA SRM color mode", limit=5)
            assert query["found"]
            full = await call("get_instruction", name="vld.128.ip", include_manual_text=True)
            assert "load128" in full["manual_text"]["operation"]
        else:
            assert not page["found"]
        print("ESP32-P4 stdio checks passed.")


if __name__ == "__main__":
    check_capture_parser()
    asyncio.run(main())
