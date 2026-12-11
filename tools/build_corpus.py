"""Build a local compressed page corpus from the pinned TRM for the Go server."""

import argparse
import gzip
import json
from pathlib import Path
import sys

import pymupdf

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from esp32p4_hw_mcp.reference import TRM_SHA256, validate_pdf


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("pdf", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    validate_pdf(args.pdf)
    with pymupdf.open(args.pdf) as pdf:
        pages = [page.get_text(sort=True) for page in pdf]
    with gzip.open(args.output, "wt", encoding="utf-8") as output:
        json.dump({"source_sha256": TRM_SHA256, "pages": pages}, output, ensure_ascii=False)


if __name__ == "__main__":
    main()
