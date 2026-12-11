"""Optional access to a user-supplied copy of the TRM."""

from functools import lru_cache
import os
import re
from pathlib import Path

from .reference import TRM_URL, cite, validate_pdf


def open_manual():
    value = os.environ.get("ESP32P4_TRM_PDF")
    if not value:
        raise ValueError(f"Set ESP32P4_TRM_PDF to the pinned TRM v1.0 PDF. Official source: {TRM_URL}")
    path = Path(value).expanduser()
    validate_pdf(path)
    try:
        import pymupdf
    except ImportError as error:
        raise ValueError("Install the corpus extra to enable text search.") from error
    return pymupdf.open(path)


@lru_cache(maxsize=1)
def page_texts():
    with open_manual() as pdf:
        return tuple(page.get_text(sort=True).strip() for page in pdf)


def page_reply(page):
    try:
        with open_manual() as pdf:
            if not 1 <= page <= len(pdf):
                return {"found": False, "reason": f"Valid printed page numbers are 1 to {len(pdf)}."}
            return {"found": True, "text": pdf[page - 1].get_text(sort=True), "citation": cite(page)}
    except (OSError, ValueError) as error:
        return {"found": False, "reason": str(error)}


def instruction_text(row):
    try:
        with open_manual() as pdf:
            pages = [pdf[index].get_text(sort=True) for index in range(row["page"] - 1, row["last_page"])]
    except (OSError, ValueError) as error:
        return {"available": False, "reason": str(error)}
    text = "\n".join(line for page in pages for line in page.splitlines()
                     if not line.lstrip().startswith(("Chapter 4", "Espressif Systems", "Submit Documentation Feedback")))
    heading = re.search(r"^4\.7\.2\.\d+[ \t]+" + re.escape(row["name"]) + r"[ \t]*$", text, re.M)
    if not heading:
        return {"available": False, "reason": "Instruction heading unavailable in local text."}
    text = re.split(r"^4\.7\.2\.\d+[ \t]+ESP\.", text[heading.end():], maxsplit=1, flags=re.M)[0]
    parts = re.split(r"^[ \t]*(Description|Operation|Schedule|Operands[ \t]+Use[ \t]+Def|Format)[ \t]*$", text, flags=re.M)
    result = {label.lower(): payload.strip() for label, payload in zip(parts[1::2], parts[2::2])
              if label in ("Description", "Operation")}
    return {"available": bool(result), **result, "citation": cite(row["page"], row["last_page"])}


def search(query, limit, context_chars):
    terms = query.casefold().split()
    if not terms:
        return {"found": False, "reason": "Specify a nonempty query."}
    try:
        pages = page_texts()
    except (OSError, ValueError) as error:
        return {"found": False, "reason": str(error)}
    phrase = " ".join(terms)
    matches = []
    for page, body in enumerate(pages, 1):
        text = " ".join(body.split())
        lowered = text.casefold()
        if all(term in lowered for term in terms):
            index = max(lowered.find(term) for term in terms)
            if phrase in lowered:
                index = lowered.index(phrase)
            matches.append((lowered.count(phrase), page, text[max(0, index - context_chars):index + len(phrase) + context_chars]))
    matches.sort(key=lambda hit: (-hit[0], hit[1]))
    return {"found": bool(matches), "total": len(matches),
            "matches": [{"citation": cite(page), "excerpt": excerpt} for _, page, excerpt in matches[:limit]]}
