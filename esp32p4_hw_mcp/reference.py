"""Versioned reference data shipped in the wheel."""

from functools import lru_cache
from hashlib import sha256
import json
from pathlib import Path

TRM_URL = "https://www.espressif.com/sites/default/files/documentation/esp32-p4_technical_reference_manual_en.pdf"
TRM_SHA256 = "450106914993dba38d84fb2717c2ba75380d5fa2885dcd08fd62479d3c3aec59"
TRM = {"document": "ESP32-P4 Technical Reference Manual", "version": "1.0",
       "sha256": TRM_SHA256, "url": TRM_URL}

IDF_REVISION = "8c19b156084a0753687347cca1f5355782893533"
IDF_REG_BASE = {
    "document": "ESP-IDF ESP32-P4 SoC register bases",
    "revision": IDF_REVISION,
    "url": f"https://github.com/espressif/esp-idf/blob/{IDF_REVISION}/"
           "components/soc/esp32p4/register/hw_ver3/soc/reg_base.h",
}
BRIDGE_BASES = {
    "CSI_BRIDGE": (0x5009F800, "DR_REG_CSI_BRG_BASE"),
    "DSI_BRIDGE": (0x500A0800, "DR_REG_DSI_BRG_BASE"),
}


def validate_pdf(path: Path):
    checksum = sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            checksum.update(chunk)
    digest = checksum.hexdigest()
    if digest != TRM_SHA256:
        raise ValueError(f"Expected TRM v1.0 SHA-256 {TRM_SHA256}, got {digest}")


@lru_cache(maxsize=1)
def data():
    return json.loads((Path(__file__).parent / "data/trm.json").read_text(encoding="utf-8"))


def cite(page: int, last_page: int | None = None):
    result = {**TRM, "page": page, "page_url": f"{TRM_URL}#page={page}"}
    if last_page and last_page != page:
        result["last_page"] = last_page
    return result
