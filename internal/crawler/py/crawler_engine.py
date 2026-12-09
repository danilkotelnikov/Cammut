#!/usr/bin/env python3
"""
arc-web-crawler Python engine.

Open-source tiered web search, fetcher, bot-shield/CAPTCHA classifier,
and structured HTML/PDF content analyzer for Arc Harness.

Protocol:
  Reads one JSON object from stdin: {"command": "search|fetch|analyze|crawl|doctor", "payload": {...}}
  Writes one JSON object to stdout: {"ok": true, ...} or {"ok": false, "code": "...", "error": "..."}
"""
from __future__ import annotations

import contextlib
import io
import ipaddress
import json
import logging
import os
import re
import socket
import sys
import time
from collections import deque
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, unquote, urljoin, urlparse

# Keep stdout strictly reserved for the single JSON response line.
logging.basicConfig(stream=sys.stderr, level=logging.ERROR)
for _noisy in ("scrapling", "curl_cffi", "trafilatura", "htmldate", "courlan", "ddgs", "primp", "httpx", "urllib3"):
    logging.getLogger(_noisy).setLevel(logging.CRITICAL)

CACHE_DIR = Path.home() / ".arc" / "cache" / "arc-web-crawler"
COOKIE_FILE = CACHE_DIR / "cookies.json"
MAX_PDF_BYTES = 80 * 1024 * 1024
MAX_HTML_BYTES = 8 * 1024 * 1024


class CrawlerError(Exception):
    def __init__(self, message: str, code: str = "WEB_PROVIDER_ERROR") -> None:
        super().__init__(message)
        self.code = code


# ---------------------------------------------------------------------------
# SSRF & Public URL Validation
# ---------------------------------------------------------------------------

def _is_public_ip(ip_str: str) -> bool:
    try:
        addr = ipaddress.ip_address(ip_str.strip("[]"))
    except ValueError:
        return False
    if isinstance(addr, ipaddress.IPv6Address) and addr.ipv4_mapped is not None:
        addr = addr.ipv4_mapped
    return bool(
        addr.is_global
        and not addr.is_private
        and not addr.is_loopback
        and not addr.is_link_local
        and not addr.is_multicast
        and not addr.is_reserved
        and not addr.is_unspecified
    )


def validate_public_url(raw_url: str) -> str:
    if not isinstance(raw_url, str) or not raw_url.strip():
        raise CrawlerError("URL must be a non-empty string", "WEB_INVALID_URL")
    url = raw_url.strip()
    parsed = urlparse(url)
    if parsed.scheme not in ("http", "https"):
        raise CrawlerError(f"Unsupported URL scheme '{parsed.scheme}'; only http and https are allowed", "WEB_BLOCKED_URL")
    if not parsed.hostname:
        raise CrawlerError("URL must include a hostname", "WEB_INVALID_URL")
    if parsed.username or parsed.password:
        raise CrawlerError("URLs with embedded credentials are not allowed", "WEB_BLOCKED_URL")

    host = parsed.hostname.lower()
    if host in ("localhost", "localhost.localdomain") or host.endswith(".local") or host.endswith(".internal"):
        raise CrawlerError(f"Blocked non-public hostname '{host}'", "WEB_BLOCKED_URL")

    # Reject non-public literal IPs immediately.
    try:
        ipaddress.ip_address(host.strip("[]"))
        if not _is_public_ip(host):
            raise CrawlerError(f"Blocked non-public IP address '{host}'", "WEB_BLOCKED_URL")
        return url
    except ValueError:
        pass

    # Resolve DNS and verify every returned IP is globally routable.
    try:
        infos = socket.getaddrinfo(host, parsed.port or (443 if parsed.scheme == "https" else 80), type=socket.SOCK_STREAM)
    except OSError as exc:
        raise CrawlerError(f"Failed to resolve hostname '{host}': {exc}", "WEB_PROVIDER_ERROR") from exc

    ips = {info[4][0] for info in infos if info and info[4]}
    if not ips:
        raise CrawlerError(f"Hostname '{host}' resolved to no addresses", "WEB_PROVIDER_ERROR")
    for ip in ips:
        if not _is_public_ip(ip):
            raise CrawlerError(f"Hostname '{host}' resolves to non-public IP '{ip}'", "WEB_BLOCKED_URL")
    return url


# ---------------------------------------------------------------------------
# Per-host Cookie Persistence (for verified bot-shield / CAPTCHA sessions)
# ---------------------------------------------------------------------------

def _cookies_enabled() -> bool:
    """ARC_COOKIE_CACHE=0 keeps a verified session in this process only (no read, no write)."""
    return _env_on("ARC_COOKIE_CACHE")


def _load_cookie_store() -> dict[str, dict[str, str]]:
    if not _cookies_enabled():
        return {}
    try:
        if COOKIE_FILE.exists():
            data = json.loads(COOKIE_FILE.read_text(encoding="utf-8"))
            if isinstance(data, dict):
                return data
    except Exception:
        pass
    return {}


def _save_host_cookies(url: str, cookies: Any) -> None:
    host = (urlparse(url).hostname or "").lower()
    if not _cookies_enabled() or not host or not cookies:
        return
    cookie_map: dict[str, str] = {}
    if isinstance(cookies, dict):
        for k, v in cookies.items():
            if isinstance(k, str) and v is not None:
                cookie_map[k] = str(v)
    elif isinstance(cookies, (list, tuple)):
        for item in cookies:
            if isinstance(item, dict) and item.get("name") and item.get("value") is not None:
                cookie_map[str(item["name"])] = str(item["value"])
    if not cookie_map:
        return
    try:
        CACHE_DIR.mkdir(parents=True, exist_ok=True)
        store = _load_cookie_store()
        existing = store.get(host, {})
        if not isinstance(existing, dict):
            existing = {}
        existing.update(cookie_map)
        store[host] = existing
        COOKIE_FILE.write_text(json.dumps(store, ensure_ascii=False, indent=2), encoding="utf-8")
    except Exception:
        pass


def _get_host_cookies(url: str) -> dict[str, str]:
    host = (urlparse(url).hostname or "").lower()
    if not host:
        return {}
    store = _load_cookie_store()
    val = store.get(host)
    return val if isinstance(val, dict) else {}


def _host_of(url: str) -> str:
    return (urlparse(str(url or "")).hostname or "").lower()


def _cookies_for_host(cookies: Any, host: str) -> list[dict[str, Any]]:
    """Keep only the cookies the browser would send to `host`: same registrable domain, not expired."""
    if not host:
        return []
    now = time.time()
    keep: list[dict[str, Any]] = []
    for item in cookies or []:
        if not isinstance(item, dict) or not item.get("name"):
            continue
        domain = str(item.get("domain") or "").lstrip(".").lower()
        if not domain:
            continue
        if not (host == domain or host.endswith("." + domain)):
            continue
        expires = item.get("expires")
        if isinstance(expires, (int, float)) and 0 < expires < now:
            continue
        keep.append(item)
    return keep


def _clear_host_cookies(url: str) -> int:
    """Forget one host's verified session. Returns the number of cookie names removed."""
    host = _host_of(url)
    if not host:
        return 0
    try:
        store = _load_cookie_store()
        removed = store.pop(host, None)
        if removed is None:
            return 0
        CACHE_DIR.mkdir(parents=True, exist_ok=True)
        COOKIE_FILE.write_text(json.dumps(store, ensure_ascii=False, indent=2), encoding="utf-8")
        return len(removed) if isinstance(removed, dict) else 0
    except Exception:
        return 0


# ---------------------------------------------------------------------------
# Bot-Shield & CAPTCHA Verifier / Classifier
# ---------------------------------------------------------------------------

def _visible_text_sample(html: str) -> str:
    if not html:
        return ""
    cleaned = re.sub(r"<(script|style|noscript|svg)[^>]*>.*?</\1>", " ", html, flags=re.I | re.S)
    cleaned = re.sub(r"<[^>]+>", " ", cleaned)
    cleaned = re.sub(r"\s+", " ", cleaned).strip()
    return cleaned


def detect_challenge(status_code: int, headers: dict[str, str], html: str) -> dict[str, Any]:
    """
    Classify anti-bot shields, JS interstitials, and CAPTCHA walls.
    Returns:
      {detected: bool, vendor: str, kind: str, solvable_auto: bool, reason: str}
    """
    hdrs = {str(k).lower(): str(v).lower() for k, v in (headers or {}).items()}
    low_html = (html or "")[:60_000].lower()
    vis = _visible_text_sample(html or "")
    vis_len = len(vis)
    title_match = re.search(r"<title[^>]*>(.*?)</title>", low_html, flags=re.S)
    title = re.sub(r"\s+", " ", title_match.group(1)).strip() if title_match else ""

    # 1. Cloudflare Managed Challenge / Turnstile / Interstitial
    cf_mitigated = hdrs.get("cf-mitigated", "")
    vis_low = vis.lower()
    cf_html_markers = (
        "/cdn-cgi/challenge-platform",
        "_cf_chl_opt",
        "cf-turnstile",
        "challenges.cloudflare.com/turnstile",
    )
    cf_active_text_markers = (
        "just a moment...",
        "checking your browser before accessing",
        "attention required! | cloudflare",
        "verify you are human by completing the action below",
        "enable javascript and cookies to continue",
    )
    has_cf_active_text = any(m in title or m in vis_low for m in cf_active_text_markers)
    has_cf_html = any(m in low_html for m in cf_html_markers)
    if (
        (cf_mitigated == "challenge" and status_code != 200)
        or has_cf_active_text
        or (status_code in (403, 429, 503) and has_cf_html)
        or (status_code == 200 and "cf-turnstile" in low_html and vis_len < 300 and "bypassed" not in vis_low)
    ):
        kind = "turnstile" if ("turnstile" in low_html or "verify you are human" in vis_low) else "js_interstitial"
        return {
            "detected": True,
            "vendor": "cloudflare",
            "kind": kind,
            "solvable_auto": True,
            "reason": f"Cloudflare {kind} detected (HTTP {status_code})",
        }

    # 2. DataDome
    if (
        "x-datadome" in hdrs
        or "geo.captcha-delivery.com" in low_html
        or ("datadome" in low_html and (status_code in (403, 429) or vis_len < 1000))
    ):
        return {
            "detected": True,
            "vendor": "datadome",
            "kind": "captcha",
            "solvable_auto": False,
            "reason": f"DataDome challenge detected (HTTP {status_code})",
        }

    # 3. PerimeterX / HUMAN Security
    if (
        "px-captcha" in low_html
        or ("perimeterx" in low_html and (status_code in (403, 429) or vis_len < 1000))
        or ("press & hold" in low_html and "human" in low_html and vis_len < 1000)
    ):
        return {
            "detected": True,
            "vendor": "perimeterx",
            "kind": "captcha",
            "solvable_auto": False,
            "reason": f"PerimeterX/HUMAN challenge detected (HTTP {status_code})",
        }

    # 4. AWS WAF
    if (
        "awswafcookiedomainlist" in low_html
        or "token.awswaf.com" in low_html
        or ("aws-waf" in low_html and status_code in (202, 403, 405))
    ):
        return {
            "detected": True,
            "vendor": "aws_waf",
            "kind": "js_interstitial",
            "solvable_auto": True,
            "reason": f"AWS WAF challenge detected (HTTP {status_code})",
        }

    # 5. Akamai Bot Manager
    if status_code in (403, 429) and (
        "edgesuite.net" in low_html
        or "akamaighost" in hdrs.get("server", "")
        or ("access denied" in title and "reference #" in low_html)
    ):
        return {
            "detected": True,
            "vendor": "akamai",
            "kind": "waf_block",
            "solvable_auto": True,
            "reason": f"Akamai WAF block detected (HTTP {status_code})",
        }

    # 6. Blocking reCAPTCHA / hCaptcha gate (avoid false positives on normal pages with embedded forms)
    is_gate_page = (
        status_code in (403, 429, 503)
        or vis_len < 700
        or any(w in title for w in ("captcha", "robot", "human", "verify", "blocked", "access denied", "security check"))
    )
    if is_gate_page and ("google.com/recaptcha" in low_html or "g-recaptcha" in low_html):
        return {
            "detected": True,
            "vendor": "recaptcha",
            "kind": "captcha",
            "solvable_auto": False,
            "reason": f"reCAPTCHA verification wall detected (HTTP {status_code})",
        }
    if is_gate_page and ("hcaptcha.com" in low_html or "h-captcha" in low_html):
        return {
            "detected": True,
            "vendor": "hcaptcha",
            "kind": "captcha",
            "solvable_auto": False,
            "reason": f"hCaptcha verification wall detected (HTTP {status_code})",
        }

    # 7. JS-required / SPA empty shell
    js_shell_markers = (
        "enable javascript",
        "you need to enable javascript",
        "javascript is required",
        "please turn javascript on",
        "browser does not support javascript",
    )
    if status_code == 200 and vis_len < 220 and "<script" in low_html and (
        any(m in low_html for m in js_shell_markers)
        or ("<div id=\"root\"" in low_html or "<div id=\"app\"" in low_html or "__next_data__" in low_html)
    ):
        return {
            "detected": True,
            "vendor": "spa_js",
            "kind": "js_render_required",
            "solvable_auto": True,
            "reason": "JavaScript-rendered SPA shell detected with minimal static text",
        }

    # 8. Generic bot-shield HTTP block
    if status_code in (403, 429, 503, 520, 521, 522) and vis_len < 1500:
        return {
            "detected": True,
            "vendor": "waf",
            "kind": "http_block",
            "solvable_auto": True,
            "reason": f"HTTP {status_code} potential bot-shield block",
        }

    return {
        "detected": False,
        "vendor": "none",
        "kind": "none",
        "solvable_auto": False,
        "reason": "",
    }


# ---------------------------------------------------------------------------
# Response Extraction & Content Analyzer (HTML / PDF / JSON / Plaintext)
# ---------------------------------------------------------------------------

def _ocr_settings() -> tuple[str, str, str, list[str]]:
    """Tesseract path, tessdata folder, languages present there ('+' joined) and requested languages missing there.

    ARC_TESSDATA wins; else ~/tessdata when it exists; else the tessdata folder next to the Tesseract executable.
    """
    tess = os.environ.get("ARC_TESSERACT") or "C:/Program Files/Tesseract-OCR/tesseract.exe"
    if not os.path.exists(tess):
        import shutil
        tess = shutil.which("tesseract") or tess
    tessdata = os.environ.get("ARC_TESSDATA", "").strip()
    if not tessdata:
        user_dir = Path.home() / "tessdata"
        tessdata = str(user_dir) if user_dir.is_dir() else os.path.join(os.path.dirname(tess), "tessdata")
    requested = [l for l in os.environ.get("ARC_OCR_LANGS", "rus+eng").split("+") if l.strip()]
    if os.path.isdir(tessdata):
        present = [l for l in requested if os.path.exists(os.path.join(tessdata, f"{l}.traineddata"))]
        missing = [l for l in requested if l not in present]
    else:
        # No folder to check: let Tesseract use its built-in default, and report every language as not found.
        present, missing = list(requested), list(requested)
    return tess, tessdata, "+".join(present), missing


def _extract_pdf(raw_bytes: bytes, max_chars: int) -> dict[str, Any]:
    import pymupdf as fitz  # PyMuPDF

    if len(raw_bytes) > MAX_PDF_BYTES:
        raise CrawlerError(f"PDF exceeds maximum size of {MAX_PDF_BYTES} bytes", "WEB_FETCH_TOO_LARGE")

    doc = fitz.open(stream=raw_bytes, filetype="pdf")
    try:
        meta_raw = doc.metadata or {}
        pages_text: list[str] = []
        total_len = 0
        truncated = False
        tess, tessdata, ocr_langs, ocr_missing_langs = _ocr_settings()
        ocr_left = int(os.environ.get("ARC_OCR_MAX_PAGES", "40"))
        ocr_pages = 0
        ocr_skipped_pages = 0
        for i, page in enumerate(doc):
            txt = page.get_text("text").strip()
            if len(txt) < 40 and (ocr_left <= 0 or not ocr_langs or not os.path.exists(tess)):
                ocr_skipped_pages += 1
            if len(txt) < 40 and ocr_left > 0 and ocr_langs and os.path.exists(tess):
                import subprocess, tempfile
                out = ""
                with tempfile.TemporaryDirectory() as td:
                    png = os.path.join(td, "p.png")
                    page.get_pixmap(dpi=300).save(png)
                    args = [tess, png, "-", "-l", ocr_langs, "--psm", "6"] + (["--tessdata-dir", tessdata] if os.path.isdir(tessdata) else [])
                    try:
                        out = subprocess.run(args, capture_output=True, timeout=180).stdout.decode("utf-8", errors="replace").strip()
                    except Exception:
                        out = ""
                if out:
                    txt = "[OCR] " + out
                    ocr_pages += 1
                ocr_left -= 1
            if txt:
                chunk = f"## Page {i + 1}\n\n{txt}"
                if total_len + len(chunk) > max_chars:
                    remaining = max(0, max_chars - total_len)
                    if remaining > 0:
                        pages_text.append(chunk[:remaining])
                    truncated = True
                    break
                pages_text.append(chunk)
                total_len += len(chunk) + 2
        markdown = "\n\n".join(pages_text)
        return {
            "content_type": "application/pdf",
            "markdown": markdown,
            "text": markdown,
            "truncated": truncated,
            "metadata": {
                "title": (meta_raw.get("title") or "").strip(),
                "author": (meta_raw.get("author") or "").strip(),
                "date": (meta_raw.get("creationDate") or "").strip(),
                "pages": len(doc),
                "ocr_pages": ocr_pages,
                "ocr_skipped_pages": ocr_skipped_pages,
                "ocr_missing_langs": ocr_missing_langs,
            },
            "headings": [f"Page {i + 1}" for i in range(min(len(doc), 30))],
            "links": [],
            "json_ld": [],
            "tables_count": 0,
            "word_count": len(markdown.split()),
        }
    finally:
        doc.close()


def _extract_html_analysis(
    html: str,
    final_url: str,
    max_chars: int = 40_000,
    selector: str = "",
    include_links: bool = True,
) -> dict[str, Any]:
    from bs4 import BeautifulSoup
    from markdownify import markdownify as md_convert
    import trafilatura

    if len(html) > MAX_HTML_BYTES:
        html = html[:MAX_HTML_BYTES]

    soup = BeautifulSoup(html, "lxml")

    # Metadata extraction (Trafilatura + HTML meta fallback)
    meta: dict[str, Any] = {}
    try:
        tmeta = trafilatura.extract_metadata(html, default_url=final_url)
        if tmeta:
            for key, attr in (
                ("title", "title"),
                ("author", "author"),
                ("date", "date"),
                ("site_name", "sitename"),
                ("description", "description"),
                ("language", "language"),
            ):
                val = getattr(tmeta, attr, None)
                if isinstance(val, str) and val.strip():
                    meta[key] = val.strip()
    except Exception:
        pass

    if not meta.get("title") and soup.title and soup.title.string:
        meta["title"] = soup.title.string.strip()
    if not meta.get("description"):
        desc_tag = soup.find("meta", attrs={"name": "description"}) or soup.find("meta", attrs={"property": "og:description"})
        if desc_tag and desc_tag.get("content"):
            meta["description"] = str(desc_tag.get("content")).strip()
    canon_tag = soup.find("link", attrs={"rel": "canonical"})
    if canon_tag and canon_tag.get("href"):
        meta["canonical_url"] = urljoin(final_url, str(canon_tag.get("href")).strip())

    # Headings outline
    headings: list[str] = []
    for h in soup.find_all(["h1", "h2", "h3"]):
        txt = re.sub(r"\s+", " ", h.get_text(" ", strip=True)).strip()
        if txt and len(headings) < 40:
            headings.append(f"{h.name}: {txt[:160]}")

    # JSON-LD structured data
    json_ld: list[Any] = []
    for script in soup.find_all("script", attrs={"type": "application/ld+json"}):
        raw_json = (script.string or script.get_text() or "").strip()
        if not raw_json or len(json_ld) >= 5:
            continue
        try:
            json_ld.append(json.loads(raw_json))
        except Exception:
            pass

    tables_count = len(soup.find_all("table"))

    # Links extraction
    links: list[dict[str, str]] = []
    if include_links:
        seen_links: set[str] = set()
        for a in soup.find_all("a", href=True):
            href = str(a.get("href") or "").strip()
            if not href or href.startswith(("#", "javascript:", "mailto:", "tel:")):
                continue
            abs_url = urljoin(final_url, href)
            parsed = urlparse(abs_url)
            if parsed.scheme not in ("http", "https"):
                continue
            clean_url = abs_url.split("#")[0]
            if clean_url in seen_links:
                continue
            seen_links.add(clean_url)
            label = re.sub(r"\s+", " ", a.get_text(" ", strip=True)).strip()[:120]
            links.append({"url": clean_url, "text": label})
            if len(links) >= 50:
                break

    # Optional CSS selector extraction using Scrapling Selector
    selector_matches: list[str] = []
    if selector and selector.strip():
        try:
            from scrapling.parser import Selector
            sel = Selector(html, url=final_url)
            for node in sel.css(selector.strip())[:50]:
                txt = re.sub(r"\s+", " ", node.get_all_text(separator=" ", strip=True)).strip()
                if txt:
                    selector_matches.append(txt[:2000])
        except Exception as exc:
            selector_matches.append(f"[selector error: {exc}]")

    # Main content Markdown: Trafilatura primary, BeautifulSoup+markdownify fallback for docs/apps
    traf_md = ""
    try:
        traf_md = trafilatura.extract(
            html,
            url=final_url,
            output_format="markdown",
            include_links=True,
            include_tables=True,
            include_formatting=True,
            favor_recall=True,
        ) or ""
    except Exception:
        traf_md = ""

    # Compute cleaned soup markdown as fallback when trafilatura strips too much (e.g., SPAs, tables, docs)
    soup_copy = BeautifulSoup(html, "lxml")
    for tag in soup_copy(["script", "style", "noscript", "svg", "iframe", "template"]):
        tag.decompose()
    main_container = soup_copy.find("main") or soup_copy.find("article") or soup_copy.body or soup_copy
    visible_plain = re.sub(r"\s+", " ", main_container.get_text(" ", strip=True)).strip()

    chosen_md = traf_md.strip()
    if len(chosen_md) < max(200, int(len(visible_plain) * 0.25)):
        try:
            bs_md = md_convert(str(main_container), heading_style="ATX", strip=["script", "style"]).strip()
            bs_md = re.sub(r"\n{3,}", "\n\n", bs_md)
            if len(bs_md) > len(chosen_md):
                chosen_md = bs_md
        except Exception:
            if not chosen_md:
                chosen_md = visible_plain

    # Post-process Markdown for clean UI rendering: remove empty image links,
    # resolve relative markdown links, and normalize vertical whitespace.
    chosen_md = re.sub(r"!\[\s*\]\([^)]*\)", "", chosen_md)
    def _resolve_md_link(m: re.Match[str]) -> str:
        prefix, label, href = m.group(1), m.group(2), m.group(3).strip()
        if not href or href.startswith(("#", "http://", "https://", "mailto:", "data:")):
            return m.group(0)
        return f"{prefix}[{label}]({urljoin(final_url, href)})"
    chosen_md = re.sub(r"(!?)\[([^\]]*)\]\(([^)\s]+)\)", _resolve_md_link, chosen_md)
    chosen_md = re.sub(r"[ \t]+\n", "\n", chosen_md)
    chosen_md = re.sub(r"\n{3,}", "\n\n", chosen_md).strip()

    truncated = len(chosen_md) > max_chars
    if truncated:
        chosen_md = chosen_md[:max_chars]

    result: dict[str, Any] = {
        "content_type": "text/html",
        "markdown": chosen_md,
        "text": chosen_md,
        "truncated": truncated,
        "metadata": meta,
        "headings": headings,
        "links": links,
        "json_ld": json_ld,
        "tables_count": tables_count,
        "word_count": len(chosen_md.split()),
    }
    if selector:
        result["selector"] = selector
        result["selector_matches"] = selector_matches
    return result


# ---------------------------------------------------------------------------
# Tiered fetcher: TLS HTTP, ordinary JS browser, bot-shield classifier
# ---------------------------------------------------------------------------

def _env_on(name: str, default: str = "1") -> bool:
    return os.environ.get(name, default).strip().lower() not in ("0", "false", "no", "off")


_RETRY_STATUSES = (429, 500, 502, 503, 504)
# Total retry sleep for the whole engine process (one fetch, or every page of one crawl). The smallest Node-side
# timeout is 45 s (web_challenge_check in mcp/server.mjs), so the sleeps stay at or under a third of it.
_SLEEP_BUDGET_S = 15.0
_sleep_used = [0.0]


def _take_sleep(delay: float) -> bool:
    """Sleep `delay` seconds if the process budget allows it; return False (no sleep) when it does not."""
    if delay <= 0:
        return True
    if _sleep_used[0] + delay > _SLEEP_BUDGET_S:
        return False
    time.sleep(delay)
    _sleep_used[0] += delay
    return True


def _decode_html(raw_bytes: bytes, ctype: str) -> str:
    """Decode by HTTP charset, then <meta charset>, then UTF-8 (fixes windows-1251, gbk, iso-8859-1 pages)."""
    import codecs
    declared: list[str] = []
    m = re.search(r"charset\s*=\s*[\"']?\s*([\w.:-]+)", ctype or "", re.I)
    if m:
        declared.append(m.group(1))
    head = raw_bytes[:4096].decode("ascii", errors="ignore")
    m2 = re.search(r"<meta[^>]+?charset\s*=\s*[\"']?\s*([\w.:-]+)", head, re.I)
    if m2:
        declared.append(m2.group(1))
    cands: list[str] = []
    for enc in declared:
        enc = enc.strip().lower()
        if enc in ("gb2312", "gbk", "x-gbk", "cp936", "euc-cn"):
            enc = "gb18030"  # superset: pages labelled gb2312 often hold GBK-only characters
        try:
            codecs.lookup(enc)
        except LookupError:
            continue
        if enc not in cands:
            cands.append(enc)
    for enc in cands + ["utf-8"]:
        try:
            return raw_bytes.decode(enc)
        except Exception:
            continue
    if cands:
        return raw_bytes.decode(cands[0], errors="replace")
    return raw_bytes.decode("utf-8", errors="replace")


def _is_cert_error(exc: BaseException) -> bool:
    # Only an untrusted chain (for example a national root CA that is not in the default store) is relaxed.
    # A hostname mismatch or an expired certificate is a stronger warning sign and is never relaxed.
    msg = str(exc).lower()
    if "(51)" in msg or "subject name" in msg or "hostname" in msg or "expired" in msg or "not yet valid" in msg:
        return False
    return ("(60)" in msg or "self signed" in msg or "self-signed" in msg or "unable to get local issuer" in msg
            or "unable to verify the first certificate" in msg or "certificate chain" in msg)


def _tls_verify_default() -> Any:
    ca_bundle = os.environ.get("ARC_CA_BUNDLE", "").strip()
    return ca_bundle if ca_bundle and os.path.exists(ca_bundle) else True


# Parsed robots.txt per "scheme://host:port" for this process (None = could not be read).
_ROBOTS_CACHE: dict[str, Any] = {}


def _robots_allowed(url: str, relaxed_hosts: set[str] | frozenset[str] = frozenset()) -> bool | None:
    """True or False from robots.txt; None when robots.txt cannot be read.

    TLS is verified first. Only on a certificate error (and ARC_TLS_RELAX on) is robots.txt read with the check
    relaxed; a host that Tier 1 already relaxed goes straight to that mode. No cookies or credentials are sent.
    The URL is checked with validate_public_url, a redirect is followed only to the same host, and the parsed
    file is cached per host for the process.
    """
    import urllib.robotparser
    pr = urlparse(url)
    host = (pr.hostname or "").lower()
    key = f"{pr.scheme}://{pr.netloc}".lower()
    if key not in _ROBOTS_CACHE:
        rp = None
        try:
            from curl_cffi import requests as cffi_requests
            robots_url = f"{pr.scheme}://{pr.netloc}/robots.txt"
            verify: Any = False if host in relaxed_hosts else _tls_verify_default()
            r = None
            for _hop in range(2):
                validate_public_url(robots_url)
                try:
                    r = cffi_requests.get(robots_url, impersonate="chrome", timeout=8, allow_redirects=False, verify=verify)
                except Exception as exc:
                    if verify is not False and _is_cert_error(exc) and _env_on("ARC_TLS_RELAX"):
                        verify = False
                        r = cffi_requests.get(robots_url, impersonate="chrome", timeout=8, allow_redirects=False, verify=False)
                    else:
                        raise
                if r.status_code in (301, 302, 303, 307, 308):
                    nxt = urljoin(robots_url, str(r.headers.get("location") or "").strip())
                    if (urlparse(nxt).hostname or "").lower() != host:
                        r = None  # never follow robots.txt to another host
                        break
                    robots_url = nxt
                    r = None
                    continue
                break
            if r is not None and r.status_code == 200 and "<html" not in (r.text or "")[:300].lower():
                rp = urllib.robotparser.RobotFileParser()
                rp.parse((r.text or "").splitlines())
        except Exception:
            rp = None
        _ROBOTS_CACHE[key] = rp
    rp = _ROBOTS_CACHE[key]
    return None if rp is None else bool(rp.can_fetch("*", url))


def _archive_allowed(live_status: int | None, challenge: dict[str, Any], bypassed: bool, person_present: bool = False) -> bool:
    """Scope of the archive fallback: a network failure (no live response), HTTP 403, 412 or 429 (after the
    retries), or a detected bot-check page. Never for 401 (authentication) or 451 (legal), even when the
    classifier also fires on that page. Never for a page the person has just verified by hand, and never
    after a visible window was opened for him: the person saw the live page, so an archive copy would hide
    the outcome of his own check.
    ARC_ARCHIVE_FALLBACK=0 turns the fallback off."""
    if bypassed or person_present:
        return False
    if live_status in (401, 451):
        return False
    if live_status is None or live_status in (403, 412, 429):
        return True
    return bool(challenge.get("detected") and challenge.get("vendor") != "spa_js" and not bypassed)


def _archive_fallback(url: str, timeout_s: int) -> dict[str, Any] | None:
    """Public Internet Archive copy of a page whose live copy is blocked. Lawful public archive; labelled in output."""
    if not _env_on("ARC_ARCHIVE_FALLBACK"):
        return None
    try:
        from curl_cffi import requests as cffi_requests
        a = cffi_requests.get("https://archive.org/wayback/available", params={"url": url}, impersonate="chrome", timeout=15).json()
        snap = (a.get("archived_snapshots") or {}).get("closest") or {}
        if not snap.get("available") or not snap.get("url"):
            return None
        ts = str(snap.get("timestamp", ""))
        raw_url = re.sub(r"/web/(\d+)/", r"/web/\1id_/", str(snap["url"]), count=1)
        r = cffi_requests.get(raw_url, impersonate="chrome", timeout=min(max(10, timeout_s), 40))
        if r.status_code != 200:
            return None
        rb = bytes(r.content or b"")
        hd = {str(k).lower(): str(v) for k, v in dict(r.headers).items()}
        is_bin = "application/pdf" in hd.get("content-type", "") or rb[:5] == b"%PDF-"
        return {"status_code": 200, "final_url": url, "headers": hd, "cookies": None, "raw_bytes": rb,
                "html": "" if is_bin else _decode_html(rb, hd.get("content-type", "")), "archive_timestamp": ts, "archive_url": str(snap["url"])}
    except Exception:
        return None


def _fetch_tier1_http(url: str, timeout_s: int, relaxed_hosts: set[str] | None = None) -> dict[str, Any]:
    from curl_cffi import requests as cffi_requests

    headers = {
        "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,application/pdf;q=0.8,*/*;q=0.8",
        "Accept-Language": "en-US,en;q=0.9",
        "Upgrade-Insecure-Requests": "1",
    }
    current_url = url
    max_hops = 6
    resp = None
    tls_verify = _tls_verify_default()
    # TLS relaxation is per host: only a host whose certificate failed is relaxed, every new hop starts verified,
    # and a relaxed request never carries cookies or an Authorization header.
    # The caller's set is filled in place, so it still knows the relaxed hosts when a later request fails.
    relaxed_hosts = relaxed_hosts if relaxed_hosts is not None else set()
    for _ in range(max_hops + 1):
        validate_public_url(current_url)
        host = (urlparse(current_url).hostname or "").lower()
        cached = _get_host_cookies(current_url) if (urlparse(current_url).scheme or "").lower() == "https" else {}
        resp = None
        attempt = 0
        while resp is None:
            relaxed = host in relaxed_hosts
            req_headers = dict(headers)
            if relaxed:
                req_headers.pop("Authorization", None)
                req_headers.pop("authorization", None)
            try:
                r = cffi_requests.get(
                    current_url,
                    impersonate="chrome",
                    headers=req_headers,
                    cookies=None if relaxed else (cached or None),
                    allow_redirects=False,
                    timeout=min(max(5, timeout_s), 25),
                    verify=False if relaxed else tls_verify,
                )
            except Exception as exc:
                if not relaxed and _is_cert_error(exc) and _env_on("ARC_TLS_RELAX"):
                    # Certificate chain not trusted: retry this host once, credential-free, with the check relaxed.
                    relaxed_hosts.add(host)
                    continue
                raise  # network failure: fetch_tiered reports it or returns the public archive copy
            if r.status_code in _RETRY_STATUSES and attempt < 3:
                ra = str(r.headers.get("retry-after") or r.headers.get("Retry-After") or "")
                delay = float(min(int(ra) if ra.isdigit() else 2 ** attempt, 20))
                if _take_sleep(delay):
                    attempt += 1
                    continue
            resp = r
        if resp.status_code in (301, 302, 303, 307, 308):
            loc = resp.headers.get("location") or resp.headers.get("Location")
            if not loc:
                break
            current_url = urljoin(current_url, str(loc).strip())
            continue
        break
    else:
        raise CrawlerError(f"Exceeded maximum of {max_hops} redirects", "WEB_REDIRECT_BLOCKED")

    if resp is None:
        raise CrawlerError(f"No HTTP response for {current_url}", "WEB_PROVIDER_ERROR")
    raw_bytes = bytes(resp.content or b"")
    resp_headers = {str(k).lower(): str(v) for k, v in dict(resp.headers).items()}
    ctype = resp_headers.get("content-type", "")
    is_binary = "application/pdf" in ctype or raw_bytes[:5] == b"%PDF-"
    html = "" if is_binary else _decode_html(raw_bytes, ctype)
    cookies_dict = dict(resp.cookies.items()) if hasattr(resp, "cookies") and resp.cookies else None
    return {
        "status_code": int(resp.status_code),
        "final_url": current_url,
        "headers": resp_headers,
        "cookies": cookies_dict,
        "raw_bytes": raw_bytes,
        "html": html,
        "tls_relaxed": bool(relaxed_hosts),
        "tls_relaxed_hosts": sorted(relaxed_hosts),
    }


def _fetch_browser(
    url: str,
    timeout_s: int,
    headless: bool = True,
    interactive_wait_s: int = 0,
) -> dict[str, Any]:
    """Render a page in an ordinary Playwright Chromium (default settings, no stealth patches, no solver).

    Headless: used only for pages that need JavaScript to show content (empty SPA shells).
    Visible (interactive_wait_s > 0): opens a window and waits for the person to pass a check himself.
    """
    from playwright.sync_api import sync_playwright

    nav_timeout_ms = int(min(max(15, timeout_s), 60) * 1000)
    last: dict[str, Any] = {}
    cleared = False
    with contextlib.redirect_stdout(sys.stderr), sync_playwright() as pw:
        browser = pw.chromium.launch(headless=headless)
        try:
            context = browser.new_context()
            cached = _get_host_cookies(url) if (urlparse(url).scheme or "").lower() == "https" else {}
            if cached:
                context.add_cookies([{"name": k, "value": v, "url": url} for k, v in cached.items()])
            page = context.new_page()
            page.on(
                "response",
                lambda r: last.update(resp=r) if r.request.is_navigation_request() and r.frame == page.main_frame else None,
            )
            first = page.goto(url, wait_until="domcontentloaded", timeout=nav_timeout_ms)
            if first is not None:
                last.setdefault("resp", first)
            try:
                page.wait_for_load_state("networkidle", timeout=8000)
            except Exception:
                pass
            def _nav_status() -> int:
                # The status of the last main-frame navigation; the challenge response keeps its 403 until the page reloads.
                r = last.get("resp")
                return int(r.status) if r is not None else 200

            html = ""
            if interactive_wait_s > 0:
                # The person passes the check in the visible window. We only watch the page; nothing is solved here.
                # A cleared page needs a clean body AND a non-error navigation, so a bare WAF block cannot count as a pass.
                deadline_t = time.monotonic() + interactive_wait_s
                clean_polls = 0
                while time.monotonic() < deadline_t:
                    try:
                        probe_html = page.content()
                    except Exception:
                        probe_html = ""
                    if probe_html.strip() and _nav_status() < 400 and not detect_challenge(200, {}, probe_html)["detected"]:
                        clean_polls += 1
                        if clean_polls >= 2:
                            cleared = True
                            break
                    else:
                        clean_polls = 0
                    page.wait_for_timeout(1500)
                if cleared:
                    try:
                        page.wait_for_load_state("networkidle", timeout=8000)
                    except Exception:
                        pass
                    html = page.content()
                    if _nav_status() >= 400 or detect_challenge(200, {}, html)["detected"]:
                        # A shield can keep its own page once after the cookie is set; one reload settles it.
                        try:
                            page.reload(wait_until="domcontentloaded", timeout=nav_timeout_ms)
                            page.wait_for_load_state("networkidle", timeout=8000)
                        except Exception:
                            pass
                        html = page.content()
                        cleared = _nav_status() < 400 and not detect_challenge(200, {}, html)["detected"]
            if not cleared:
                html = page.content()
                cleared = False
            resp = last.get("resp")
            status = int(resp.status) if resp is not None else 200
            headers = {str(k).lower(): str(v) for k, v in (resp.headers if resp is not None else {}).items()}
            cookies = context.cookies()
            final_url = page.url or url
        finally:
            browser.close()
    if interactive_wait_s > 0 and cleared and (urlparse(final_url).scheme or "").lower() == "https":
        # Only a cleared check is worth keeping, and only for its own host over TLS.
        # A half-passed check must not overwrite a good cached session.
        _save_host_cookies(final_url, _cookies_for_host(cookies, _host_of(final_url)))
    return {
        "status_code": status,
        "final_url": final_url,
        "headers": headers,
        "cookies": cookies,
        "raw_bytes": html.encode("utf-8", errors="replace"),
        "html": html,
        "challenge_cleared": bool(cleared),
    }


def fetch_tiered(
    url: str,
    mode: str = "auto",
    interactive_captcha: bool = False,
    timeout_s: int = 45,
    max_chars: int = 40_000,
    selector: str = "",
    include_links: bool = True,
    interactive_wait_s: int = 90,
) -> dict[str, Any]:
    validated_url = validate_public_url(url)
    tier_used = "http_impersonate"
    initial_challenge: dict[str, Any] = {"detected": False, "vendor": "none", "kind": "none", "solvable_auto": False, "reason": ""}
    final_challenge = initial_challenge
    bot_shield_bypassed = False
    verification_status = "clean"
    fetched: dict[str, Any] | None = None
    tier1_error: str | None = None
    relaxed_hosts: set[str] = set()
    live_failed = [False]   # set when the live Tier 1 request raised; read by access_flags()

    def access_flags() -> dict[str, Any]:
        # Same keys on every result. tls_relaxed covers the live Tier 1 requests; browser and archive requests verify TLS.
        return {
            "tls_relaxed": bool(relaxed_hosts),
            "tls_relaxed_hosts": sorted(relaxed_hosts),
            # No extra robots.txt request after the live host failed (keeps the wall-clock inside the Node timeout).
            "robots_allowed": None if live_failed[0] else _robots_allowed(validated_url, frozenset(relaxed_hosts)),
        }

    # Tier 1: Fast TLS-impersonated HTTP
    if mode not in ("browser", "stealth"):
        try:
            fetched = _fetch_tier1_http(validated_url, timeout_s=min(timeout_s, 20), relaxed_hosts=relaxed_hosts)
            relaxed_hosts.update(fetched.get("tls_relaxed_hosts") or [])
            # Re-validate final redirect destination against SSRF
            if fetched["final_url"] != validated_url:
                validate_public_url(fetched["final_url"])
        except CrawlerError:
            raise
        except Exception as exc:
            tier1_error = str(exc)
            fetched = None
            live_failed[0] = True

    # Handle direct non-HTML (PDF, JSON, plain text) returned cleanly by Tier 1
    if fetched is not None:
        ctype = fetched["headers"].get("content-type", "")
        is_pdf = "application/pdf" in ctype or fetched["raw_bytes"][:5] == b"%PDF-"
        if is_pdf:
            analysis = _extract_pdf(fetched["raw_bytes"], max_chars=max_chars)
            return {
                "ok": True,
                **access_flags(),
                "url": validated_url,
                "final_url": fetched["final_url"],
                "status_code": fetched["status_code"],
                "tier": tier_used,
                "bot_shield_bypassed": False,
                "verification_status": "clean",
                "initial_challenge": initial_challenge,
                "challenge": final_challenge,
                **analysis,
            }
        if "application/json" in ctype or "text/plain" in ctype or "application/xml" in ctype or "text/xml" in ctype:
            raw_txt = _decode_html(fetched["raw_bytes"], ctype)
            truncated = len(raw_txt) > max_chars
            content = raw_txt[:max_chars] if truncated else raw_txt
            return {
                "ok": True,
                **access_flags(),
                "url": validated_url,
                "final_url": fetched["final_url"],
                "status_code": fetched["status_code"],
                "tier": tier_used,
                "bot_shield_bypassed": False,
                "verification_status": "clean",
                "initial_challenge": initial_challenge,
                "challenge": final_challenge,
                "content_type": ctype.split(";")[0].strip() or "text/plain",
                "markdown": content,
                "text": content,
                "truncated": truncated,
                "metadata": {},
                "headings": [],
                "links": [],
                "json_ld": [],
                "tables_count": 0,
                "word_count": len(content.split()),
            }

        initial_challenge = detect_challenge(fetched["status_code"], fetched["headers"], fetched["html"])
        final_challenge = initial_challenge

    # Tier 2: ordinary JS-rendering browser. Policy: it runs only for an explicit browser mode or for an
    # empty SPA shell. A WAF, Cloudflare/Turnstile page or a 403/429 bot-shield block does not start the
    # browser. The block is reported by the classifier; the person may pass it himself in Tier 3
    # (interactive_captcha=true). After that, only a public Internet Archive copy may be returned, labelled
    # as such (see the archive step below). Nothing is solved or bypassed.
    should_render = mode in ("browser", "stealth") or (
        mode == "auto" and initial_challenge.get("vendor") == "spa_js"
    )
    if initial_challenge["detected"] and initial_challenge.get("vendor") != "spa_js":
        verification_status = "manual_verification_required"
    if should_render:
        try:
            rendered = _fetch_browser(validated_url, timeout_s=timeout_s, headless=True)
            if rendered["final_url"] != validated_url:
                validate_public_url(rendered["final_url"])
            fetched = rendered
            tier_used = "js_browser"
            final_challenge = detect_challenge(fetched["status_code"], fetched["headers"], fetched["html"])
            verification_status = "manual_verification_required" if final_challenge["detected"] else "clean"
        except CrawlerError:
            raise
        except Exception as exc:
            if fetched is None:
                raise CrawlerError(f"JS-rendering browser failed: {exc}", "WEB_PROVIDER_ERROR") from exc

    # Tier 3: on request only, open a visible ordinary browser and let the person pass the check himself.
    override_error = ""
    override_attempted = False
    if final_challenge["detected"] and final_challenge.get("vendor") != "spa_js" and interactive_captcha:
        override_attempted = True
        try:
            inter_res = _fetch_browser(
                validated_url,
                timeout_s=timeout_s,
                headless=False,
                interactive_wait_s=max(30, min(180, int(interactive_wait_s))),
            )
            if inter_res["final_url"] != validated_url:
                validate_public_url(inter_res["final_url"])
            fetched = inter_res
            tier_used = "interactive_browser"
            if inter_res.get("challenge_cleared"):
                # Judge the page the person reached by its body. The navigation status and headers still
                # describe the challenge response, so they must not veto a cleared check here.
                final_challenge = detect_challenge(200, {}, fetched["html"])
                if not final_challenge["detected"]:
                    bot_shield_bypassed = True
                    verification_status = "verified_interactively"
                else:
                    verification_status = "manual_verification_required"
            else:
                final_challenge = detect_challenge(fetched["status_code"], fetched["headers"], fetched["html"])
                verification_status = "manual_verification_required"
        except Exception as exc:
            # The window could not open or the wait failed; say so instead of dropping the request silently.
            override_error = f"{type(exc).__name__}: {exc}"
            verification_status = "manual_verification_required"

    # Archive step: when the live page is blocked, return the public Internet Archive copy, clearly labelled.
    live_status = fetched["status_code"] if fetched is not None else None
    archive_info: dict[str, Any] = {}
    if _archive_allowed(live_status, final_challenge, bot_shield_bypassed, override_attempted):
        arch = _archive_fallback(validated_url, timeout_s)
        if arch is not None:
            fetched = arch
            tier_used = "web_archive"
            archive_info = {
                "archive_copy": True,
                "archive_notice": f"Public Internet Archive copy from {arch['archive_timestamp']} ({arch['archive_url']}); "
                                  f"not the live page (live {'HTTP ' + str(live_status) if live_status is not None else 'request failed'}).",
                "archive_timestamp": arch["archive_timestamp"], "archive_url": arch["archive_url"], "live_status": live_status,
                "live_error": tier1_error,
            }
            if arch["raw_bytes"][:5] == b"%PDF-":
                analysis = _extract_pdf(arch["raw_bytes"], max_chars=max_chars)
                return {"ok": True, "url": validated_url, "final_url": validated_url, "status_code": 200, "tier": tier_used, "bot_shield_bypassed": False,
                        "verification_status": verification_status, "initial_challenge": initial_challenge, "challenge": final_challenge,
                        **access_flags(), **archive_info, **analysis}
    if fetched is None:
        raise CrawlerError(
            f"Tier 1 TLS HTTP fetch failed: {tier1_error or 'unknown error'}; no public archive copy",
            "WEB_PROVIDER_ERROR",
        )
    analysis = _extract_html_analysis(
        fetched["html"],
        final_url=fetched["final_url"],
        max_chars=max_chars,
        selector=selector,
        include_links=include_links,
    )

    return {
        "ok": True,
        "url": validated_url,
        "final_url": fetched["final_url"],
        "status_code": fetched["status_code"],
        "tier": tier_used,
        "bot_shield_bypassed": bot_shield_bypassed,
        "verification_status": verification_status,
        "initial_challenge": initial_challenge,
        "challenge": final_challenge,
        **({"override_error": override_error} if override_error else {}),
        **access_flags(),
        **archive_info,
        **analysis,
    }


# ---------------------------------------------------------------------------
# Keyless Multi-Engine Web Search (DDGS + optional SearXNG + Stealth HTML fallback)
# ---------------------------------------------------------------------------

def _unwrap_ddg_url(href: str) -> str:
    if "duckduckgo.com/l/?" in href:
        qs = parse_qs(urlparse(href).query)
        uddg = qs.get("uddg")
        if uddg and uddg[0]:
            return unquote(uddg[0])
    return href


def _search_searxng(query: str, max_results: int, searxng_url: str) -> list[dict[str, str]]:
    import httpx

    base = searxng_url.rstrip("/")
    resp = httpx.get(
        f"{base}/search",
        params={"q": query, "format": "json"},
        timeout=12.0,
        headers={"Accept": "application/json", "User-Agent": "arc-web-crawler/0.1"},
    )
    resp.raise_for_status()
    data = resp.json()
    sources: list[dict[str, str]] = []
    seen: set[str] = set()
    for item in data.get("results", []):
        u = str(item.get("url") or "").strip()
        if not u or u in seen or not u.startswith(("http://", "https://")):
            continue
        seen.add(u)
        src: dict[str, str] = {"url": u}
        if item.get("title"):
            src["title"] = str(item["title"]).strip()
        if item.get("content"):
            src["snippet"] = str(item["content"]).strip()
        if item.get("publishedDate"):
            src["publishedAt"] = str(item["publishedDate"]).strip()
        sources.append(src)
        if len(sources) >= max_results:
            break
    return sources


def _search_ddgs(query: str, max_results: int) -> list[dict[str, str]]:
    from ddgs import DDGS

    # "auto" picks backends at random and sometimes returns nothing; then try named backends in turn.
    raw: list[dict[str, Any]] = []
    last_exc: Exception | None = None
    with contextlib.redirect_stdout(sys.stderr):
        for backend in ("auto", "bing", "yahoo", "google"):
            try:
                raw = DDGS().text(query, max_results=max_results, backend=backend) or []
            except Exception as exc:
                last_exc = exc
                continue
            if raw:
                break
    if not raw and last_exc is not None:
        raise last_exc
    sources: list[dict[str, str]] = []
    seen: set[str] = set()
    for item in raw:
        u = str(item.get("href") or item.get("url") or "").strip()
        if not u or u in seen or not u.startswith(("http://", "https://")):
            continue
        seen.add(u)
        src: dict[str, str] = {"url": u}
        if item.get("title"):
            src["title"] = str(item["title"]).strip()
        if item.get("body") or item.get("snippet"):
            src["snippet"] = str(item.get("body") or item.get("snippet")).strip()
        sources.append(src)
        if len(sources) >= max_results:
            break
    return sources


def _search_ddg_html_fallback(query: str, max_results: int) -> list[dict[str, str]]:
    from bs4 import BeautifulSoup
    from scrapling.fetchers import Fetcher
    from urllib.parse import quote_plus

    url = f"https://html.duckduckgo.com/html/?q={quote_plus(query)}"
    with contextlib.redirect_stdout(sys.stderr):
        resp = Fetcher.get(url, impersonate="chrome", stealthy_headers=False, timeout=15)
    html = str(getattr(resp, "html_content", "") or "")
    soup = BeautifulSoup(html, "lxml")
    sources: list[dict[str, str]] = []
    seen: set[str] = set()
    for res in soup.select(".result"):
        a = res.select_one("a.result__a")
        if not a or not a.get("href"):
            continue
        u = _unwrap_ddg_url(str(a.get("href")).strip())
        if not u.startswith(("http://", "https://")) or u in seen:
            continue
        seen.add(u)
        src: dict[str, str] = {"url": u, "title": a.get_text(" ", strip=True)}
        snip = res.select_one(".result__snippet")
        if snip:
            src["snippet"] = snip.get_text(" ", strip=True)
        sources.append(src)
        if len(sources) >= max_results:
            break
    return sources


def cmd_search(payload: dict[str, Any]) -> dict[str, Any]:
    query = str(payload.get("query") or "").strip()
    if not query:
        raise CrawlerError("Search query must be non-empty", "WEB_PROVIDER_ERROR")
    max_results = max(1, min(20, int(payload.get("max_results") or 8)))
    searxng_url = str(payload.get("searxng_url") or os.environ.get("ARC_SEARXNG_URL") or "").strip()

    errors: list[str] = []

    if searxng_url:
        try:
            sources = _search_searxng(query, max_results, searxng_url)
            if sources:
                return {"ok": True, "engine": "searxng", "sources": sources, "truncated": False}
        except Exception as exc:
            errors.append(f"searxng: {exc}")

    try:
        sources = _search_ddgs(query, max_results)
        if sources:
            return {"ok": True, "engine": "ddgs", "sources": sources, "truncated": False}
    except Exception as exc:
        errors.append(f"ddgs: {exc}")

    try:
        sources = _search_ddg_html_fallback(query, max_results)
        if sources:
            return {"ok": True, "engine": "ddg_html_stealth", "sources": sources, "truncated": False}
    except Exception as exc:
        errors.append(f"ddg_html_stealth: {exc}")

    if errors:
        raise CrawlerError(f"All search backends failed ({'; '.join(errors)})", "WEB_PROVIDER_ERROR")
    return {"ok": True, "engine": "ddgs", "sources": [], "truncated": False}


# ---------------------------------------------------------------------------
# Bounded Same-Origin Crawler
# ---------------------------------------------------------------------------

def cmd_crawl(payload: dict[str, Any]) -> dict[str, Any]:
    start_url = validate_public_url(str(payload.get("url") or ""))
    max_pages = max(1, min(15, int(payload.get("max_pages") or 5)))
    max_depth = max(0, min(2, int(payload.get("max_depth") if payload.get("max_depth") is not None else 1)))
    path_prefix = str(payload.get("path_prefix") or "").strip()
    mode = str(payload.get("mode") or "auto")
    max_chars_per_page = max(1000, min(50_000, int(payload.get("max_chars_per_page") or 12_000)))
    timeout_s = max(10, min(45, int(payload.get("timeout_s") or 30)))
    # Manual override, once per crawl by default: the person passes the check in one visible window, the
    # clearance is cached for that host, and the rest of the same-origin pages reuse it without a window.
    interactive_captcha = bool(payload.get("interactive_captcha", False))
    interactive_budget = max(0, min(5, int(payload.get("interactive_budget") if payload.get("interactive_budget") is not None else 1)))
    interactive_wait_s = max(30, min(180, int(payload.get("interactive_wait_s") or 90)))

    start_parsed = urlparse(start_url)
    origin = (start_parsed.scheme, start_parsed.netloc.lower())

    queue: deque[tuple[str, int]] = deque([(start_url.split("#")[0], 0)])
    visited: set[str] = set()
    pages: list[dict[str, Any]] = []

    while queue and len(pages) < max_pages:
        current_url, depth = queue.popleft()
        if current_url in visited:
            continue
        visited.add(current_url)
        try:
            use_interactive = interactive_captcha and interactive_budget > 0
            res = fetch_tiered(
                current_url,
                mode=mode,
                interactive_captcha=use_interactive,
                interactive_wait_s=interactive_wait_s,
                timeout_s=timeout_s,
                max_chars=max_chars_per_page,
                include_links=True,
            )
            if use_interactive and (res.get("tier") == "interactive_browser" or res.get("override_error")):
                # One opened window costs one unit, cleared or not: the budget caps pop-ups, not successes.
                interactive_budget -= 1
            pages.append({
                "url": res["final_url"],
                "depth": depth,
                "status_code": res["status_code"],
                "tier": res["tier"],
                "bot_shield_bypassed": res["bot_shield_bypassed"],
                "verification_status": res["verification_status"],
                "challenge_vendor": (res.get("challenge") or {}).get("vendor", "none"),
                "override_error": res.get("override_error", ""),
                "tls_relaxed": bool(res.get("tls_relaxed")),
                "robots_allowed": res.get("robots_allowed"),
                "archive_copy": bool(res.get("archive_copy")),
                "archive_timestamp": res.get("archive_timestamp", ""),
                "title": (res.get("metadata") or {}).get("title", ""),
                "word_count": res.get("word_count", 0),
                "headings": res.get("headings", [])[:12],
                "markdown": res.get("markdown", ""),
                "truncated": res.get("truncated", False),
            })
            if depth < max_depth:
                for lnk in res.get("links") or []:
                    u = lnk.get("url", "")
                    p = urlparse(u)
                    if (p.scheme, p.netloc.lower()) != origin:
                        continue
                    if path_prefix and not p.path.startswith(path_prefix):
                        continue
                    if u not in visited:
                        queue.append((u, depth + 1))
        except Exception as exc:
            pages.append({
                "url": current_url,
                "depth": depth,
                "error": str(exc),
            })

    return {
        "ok": True,
        "start_url": start_url,
        "pages_crawled": len(pages),
        "interactive_captcha": interactive_captcha,
        "interactive_windows_left": interactive_budget,
        "pages": pages,
    }


def cmd_cookie_cache(payload: dict[str, Any]) -> dict[str, Any]:
    """Inspect or forget the per-host verified sessions. Cookie values never leave the cache."""
    action = str(payload.get("action") or "get").strip().lower()
    url = str(payload.get("url") or "")
    host = _host_of(url)
    if not host:
        raise CrawlerError("cookie_cache needs a URL with a hostname", "WEB_INVALID_URL")
    enabled = _cookies_enabled()
    if action == "clear":
        return {"ok": True, "host": host, "enabled": enabled, "cleared": _clear_host_cookies(url)}
    if action == "set":
        cookies = payload.get("cookies") or {}
        if not isinstance(cookies, dict):
            raise CrawlerError("cookies must be an object of name -> value", "WEB_PROVIDER_ERROR")
        _save_host_cookies(url, cookies)
    names = sorted(_get_host_cookies(url))
    return {"ok": True, "host": host, "enabled": enabled, "count": len(names), "names": names}


def cmd_doctor(_payload: dict[str, Any]) -> dict[str, Any]:
    import importlib.util

    deps = {}
    for mod in ("scrapling", "curl_cffi", "patchright", "trafilatura", "ddgs", "bs4", "lxml", "markdownify", "pymupdf"):
        deps[mod] = bool(importlib.util.find_spec(mod))
    return {
        "ok": True,
        "python": sys.executable,
        "version": sys.version.split()[0],
        "dependencies": deps,
        "cookie_cache": str(COOKIE_FILE),
        "cookie_cache_enabled": _cookies_enabled(),
    }


def main() -> int:
    try:
        raw = sys.stdin.read()
        req = json.loads(raw) if raw.strip() else {}
        cmd = str(req.get("command") or "")
        payload = req.get("payload") or {}

        if cmd == "search":
            out = cmd_search(payload)
        elif cmd == "fetch":
            out = fetch_tiered(
                url=str(payload.get("url") or ""),
                mode=str(payload.get("mode") or "auto"),
                interactive_captcha=bool(payload.get("interactive_captcha", False)),
                timeout_s=int(payload.get("timeout_s") or 45),
                max_chars=int(payload.get("max_chars") or 100_000),
                include_links=False,
                interactive_wait_s=int(payload.get("interactive_wait_s") or 90),
            )
        elif cmd == "analyze":
            out = fetch_tiered(
                url=str(payload.get("url") or ""),
                mode=str(payload.get("mode") or "auto"),
                interactive_captcha=bool(payload.get("interactive_captcha", False)),
                timeout_s=int(payload.get("timeout_s") or 60),
                max_chars=int(payload.get("max_chars") or 40_000),
                selector=str(payload.get("selector") or ""),
                include_links=bool(payload.get("include_links", True)),
                interactive_wait_s=int(payload.get("interactive_wait_s") or 90),
            )
        elif cmd == "crawl":
            out = cmd_crawl(payload)
        elif cmd == "cookie_cache":
            out = cmd_cookie_cache(payload)
        elif cmd == "doctor":
            out = cmd_doctor(payload)
        elif cmd in ("download", "bioart_entry"):
            # The download helpers import this module by name; register it so they share one robots cache.
            sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
            sys.modules.setdefault("crawler_engine", sys.modules[__name__])
            import download_engine
            out = download_engine.cmd_download(payload) if cmd == "download" else download_engine.cmd_bioart_entry(payload)
        elif cmd == "detect_challenge":
            out = {
                "ok": True,
                "challenge": detect_challenge(
                    int(payload.get("status_code") or 200),
                    payload.get("headers") or {},
                    str(payload.get("html") or ""),
                ),
            }
        else:
            raise CrawlerError(f"Unknown command '{cmd}'", "WEB_PROVIDER_ERROR")

        sys.stdout.write(json.dumps(out, ensure_ascii=False) + "\n")
        sys.stdout.flush()
        return 0
    except CrawlerError as exc:
        sys.stdout.write(json.dumps({"ok": False, "code": exc.code, "error": str(exc)}, ensure_ascii=False) + "\n")
        sys.stdout.flush()
        return 0
    except Exception as exc:
        sys.stdout.write(json.dumps({"ok": False, "code": "WEB_PROVIDER_ERROR", "error": f"{type(exc).__name__}: {exc}"}, ensure_ascii=False) + "\n")
        sys.stdout.flush()
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
