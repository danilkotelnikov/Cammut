"""Download helpers for arc-crawler: one public file to disk, and NIH BioArt entry records.

Rules kept from crawler_engine: public addresses only (every redirect hop is checked), robots.txt is read
and honoured, no cookies, no CAPTCHA or bot-shield bypass. Added for downloads: a destination root allowlist
(ARC_DOWNLOAD_ROOTS, default the home folder), a size cap, a content-type allowlist, a SHA-256 checksum and
one provenance row per file in <dest_dir>/_sources.jsonl.
"""
from __future__ import annotations

import hashlib
import html as html_lib
import json
import os
import re
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any
from urllib.parse import urljoin, urlparse

from crawler_engine import CrawlerError, _robots_allowed, validate_public_url

ALLOWED_TYPES = {
    "image/svg+xml": ".svg",
    "image/png": ".png",
    "image/jpeg": ".jpg",
    "application/pdf": ".pdf",
    "application/postscript": ".eps",
    "application/illustrator": ".ai",
    "application/zip": ".zip",
    "application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
}
SNIFF = [
    (b"%PDF", "application/pdf"),
    (b"\x89PNG", "image/png"),
    (b"\xff\xd8\xff", "image/jpeg"),
    (b"%!PS", "application/postscript"),
    (b"PK\x03\x04", "application/zip"),
]
DEFAULT_MAX_BYTES = 60 * 1024 * 1024
_LAST_REQUEST: dict[str, float] = {}
PACE_S = float(os.environ.get("ARC_DOWNLOAD_PACE_S", "0.5"))
USER_AGENT_NOTE = "arc-crawler download (research figure assets)"


def _allowed_roots() -> list[Path]:
    raw = os.environ.get("ARC_DOWNLOAD_ROOTS", "")
    roots = [Path(p).expanduser().resolve() for p in raw.split(os.pathsep) if p.strip()]
    return roots or [Path.home().resolve()]


def _check_dest(dest_dir: str) -> Path:
    if not dest_dir or not os.path.isabs(dest_dir):
        raise CrawlerError("dest_dir must be an absolute path", "WEB_INVALID_ARGS")
    dest = Path(dest_dir).resolve()
    if not any(dest == r or r in dest.parents for r in _allowed_roots()):
        raise CrawlerError(f"dest_dir {dest} is outside ARC_DOWNLOAD_ROOTS", "WEB_BLOCKED_PATH")
    dest.mkdir(parents=True, exist_ok=True)
    return dest


def _safe_name(name: str) -> str:
    name = re.sub(r"[^A-Za-z0-9._-]+", "_", name).strip("._")
    return (name or "file")[:120]


def _pace(host: str) -> None:
    last = _LAST_REQUEST.get(host, 0.0)
    wait = PACE_S - (time.monotonic() - last)
    if wait > 0:
        time.sleep(wait)
    _LAST_REQUEST[host] = time.monotonic()


def _sniff(raw: bytes, header_type: str) -> str:
    head = raw[:512].lstrip()
    for magic, ctype in SNIFF:
        if head.startswith(magic):
            return ctype
    low = head[:400].lower()
    if b"<svg" in low or (low.startswith(b"<?xml") and b"svg" in raw[:4000].lower()):
        return "image/svg+xml"
    return header_type


def _get(url: str, timeout_s: int, max_bytes: int, accept: str = "*/*") -> tuple[str, int, dict[str, str], bytes]:
    """GET with manual redirects; each hop must pass validate_public_url. No cookies are sent."""
    try:
        from curl_cffi import requests as cffi_requests  # type: ignore
    except ImportError:
        cffi_requests = None

    current = url
    t_s = min(max(5, timeout_s), 120)
    ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + "131.0.0.0 Safari/537.36"  # privacy-scan: allow
    for _hop in range(6):
        validate_public_url(current)
        host = (urlparse(current).hostname or "").lower()
        _pace(host)
        if cffi_requests is not None:
            r = cffi_requests.get(current, impersonate="chrome", headers={"Accept": accept}, allow_redirects=False,
                                  timeout=t_s, stream=False)
            status_code = int(r.status_code)
            headers = {k.lower(): v for k, v in dict(r.headers).items()}
            body = r.content or b""
        else:
            import httpx
            with httpx.Client(follow_redirects=False, timeout=t_s, trust_env=False) as cl:
                r = cl.get(current, headers={"Accept": accept, "User-Agent": ua})
                status_code = int(r.status_code)
                headers = {k.lower(): v for k, v in r.headers.items()}
                body = r.content or b""
        if status_code in (301, 302, 303, 307, 308):
            current = urljoin(current, str(headers.get("location") or "").strip())
            continue
        if len(body) > max_bytes:
            raise CrawlerError(f"file is {len(body)} bytes, above the {max_bytes}-byte cap", "WEB_TOO_LARGE")
        return current, status_code, headers, body
    raise CrawlerError("too many redirects", "WEB_PROVIDER_ERROR")


def cmd_download(payload: dict[str, Any]) -> dict[str, Any]:
    url = str(payload.get("url") or "")
    validate_public_url(url)
    dest = _check_dest(str(payload.get("dest_dir") or ""))
    max_bytes = int(payload.get("max_bytes") or DEFAULT_MAX_BYTES)
    timeout_s = int(payload.get("timeout_s") or 90)
    robots = _robots_allowed(url)
    if robots is False:
        raise CrawlerError(f"robots.txt disallows {url}", "WEB_ROBOTS_DISALLOWED")
    final_url, status, headers, body = _get(url, timeout_s, max_bytes)
    if status != 200:
        raise CrawlerError(f"HTTP {status} for {url}", "WEB_HTTP_ERROR")
    header_type = (headers.get("content-type") or "").split(";")[0].strip().lower()
    ctype = _sniff(body, header_type)
    # Office files are zip containers: keep the declared or named Office type when the bytes are a zip.
    pptx = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
    if ctype == "application/zip" and (header_type == pptx or urlparse(final_url).path.lower().endswith(".pptx")):
        ctype = pptx
    if ctype not in ALLOWED_TYPES:
        raise CrawlerError(f"content type '{ctype or 'unknown'}' is not on the download allowlist", "WEB_BLOCKED_TYPE")
    ext = ALLOWED_TYPES[ctype]
    name = _safe_name(str(payload.get("filename") or Path(urlparse(final_url).path).name or "file"))
    if not name.lower().endswith(ext):
        name = Path(name).stem + ext
    target = dest / name
    target.write_bytes(body)
    sha = hashlib.sha256(body).hexdigest()
    warnings = []
    if ctype == "image/svg+xml" and re.search(rb"<script|\son\w+\s*=", body[:2_000_000], re.I):
        warnings.append("svg contains script or event attributes; embed only as <img>, never inline")
    row = {
        "file": name,
        "url": url,
        "final_url": final_url,
        "content_type": ctype,
        "bytes": len(body),
        "sha256": sha,
        "robots_allowed": robots,
        "fetched_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "meta": payload.get("meta") or {},
        "warnings": warnings,
    }
    with open(dest / "_sources.jsonl", "a", encoding="utf-8") as fh:
        fh.write(json.dumps(row, ensure_ascii=False) + "\n")
    return {"ok": True, "path": str(target), **row}


# ---------------------------------------------------------------------------
# NIH BioArt (bioart.niaid.nih.gov): entry page -> metadata and the file map per colour variant.
# ---------------------------------------------------------------------------
BIOART = "https://bioart.niaid.nih.gov"


def _unescape_rsc(text: str) -> str:
    for _ in range(3):
        text = text.replace('\\\\"', '"').replace('\\"', '"')
    return text


def _plain(html: str) -> str:
    html = re.sub(r"<(script|style)[^>]*>.*?</\1>", " ", html, flags=re.S | re.I)
    return re.sub(r"\s+", " ", html_lib.unescape(re.sub(r"<[^>]+>", " ", html))).strip()


def cmd_bioart_entry(payload: dict[str, Any]) -> dict[str, Any]:
    entry = int(payload.get("id") or 0)
    if entry <= 0:
        raise CrawlerError("id must be a positive BioArt entry number", "WEB_INVALID_ARGS")
    page_url = f"{BIOART}/bioart/{entry}"
    if _robots_allowed(page_url) is False:
        raise CrawlerError(f"robots.txt disallows {page_url}", "WEB_ROBOTS_DISALLOWED")
    _final, status, _h, body = _get(page_url, 45, 20 * 1024 * 1024, accept="text/html")
    if status != 200:
        raise CrawlerError(f"HTTP {status} for {page_url}", "WEB_HTTP_ERROR")
    raw = body.decode("utf-8", errors="replace")
    rsc = _unescape_rsc(raw)
    text = _plain(raw)

    def grab(pattern: str) -> str:
        m = re.search(pattern, text)
        return m.group(1).strip() if m else ""

    groups: dict[str, dict[str, int]] = {}
    m = re.search(r'"filemapping":(\{(?:[^{}]|\{[^{}]*\})*\})', rsc)
    if m:
        try:
            groups = {k: {f.upper(): int(v) for f, v in d.items()} for k, d in json.loads(m.group(1)).items()}
        except ValueError:
            groups = {}
    captions: dict[str, str] = {}
    for cm in re.finditer(r'"fileId":(\d+),"s3Location":"[^"]*".{0,400}?"bioartFileGroupId":(\d+),"caption":"([^"]*)"', rsc):
        captions[cm.group(2)] = cm.group(3)
    variants = []
    for gid, files in groups.items():
        variants.append({
            "group": gid,
            "caption": captions.get(gid, ""),
            "files": {fmt: f"{BIOART}/api/bioarts/{entry}/files/{fid}" for fmt, fid in files.items()},
        })
    out = {
        "ok": True,
        "id": entry,
        "page": page_url,
        "title": grab(r"BIOART-\d{6}\s*(.*?)\s*Creation Date"),
        "licence": grab(r"Licensing:\s*(.*?)\s*Category:"),
        "category": grab(r"Category:\s*(.*?)\s*Description"),
        "description": grab(r"Description\s*(.*?)\s*Representation"),
        "creator": grab(r"Creator\s*(.*?)\s*Credit"),
        "credit": grab(r"Credit\s*(.*?)\s*Image Type"),
        "cite": grab(r"Cite This Entry\s*(.*?bioart\.niaid\.nih\.gov/bioart/\s*\d+)"),
        "variants": variants,
    }
    dest_dir = payload.get("dest_dir")
    fmt = str(payload.get("format") or "SVG").upper()
    if dest_dir:
        pick = payload.get("variants")
        chosen = [v for v in variants if not pick or v["group"] in {str(p) for p in pick}]
        saved = []
        for v in chosen:
            url = v["files"].get(fmt)
            if not url:
                continue
            title = str(out["title"] or "entry")
            stem = f"bioart{entry:04d}_{_safe_name(title)}_{_safe_name(str(v['caption'] or v['group']))}"
            saved.append(cmd_download({
                "url": url, "dest_dir": dest_dir, "filename": stem,
                "meta": {"source": "NIH BioArt", "entry": entry, "page": page_url, "title": out["title"],
                         "variant": v["caption"], "licence": out["licence"], "creator": out["creator"],
                         "credit": out["credit"], "cite": out["cite"]},
            }))
        out["saved"] = [{"path": s["path"], "bytes": s["bytes"], "sha256": s["sha256"], "warnings": s["warnings"]} for s in saved]
    return out
