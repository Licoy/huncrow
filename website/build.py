#!/usr/bin/env python3
"""Builds the Huncrow website: static HTML rendered with Jinja2 for every
page in every language of i18n/ (matching Huncrow's built-in locales), with
latest GitHub release assets, the Open Graph images from og/ (drawn by
og.py), sitemap, robots.txt and llms.txt.

    python3 website/build.py                         # into website/_site
    python3 website/build.py --serve                 # build for localhost, then serve
    python3 website/build.py --base-url URL --strict # what CI runs

See website/README.md.
"""

from __future__ import annotations

import argparse
import datetime as dt
import functools
import hashlib
import http.server
import json
import math
import os
import re
import shutil
import subprocess
import sys
import urllib.error
import urllib.request
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlsplit

from jinja2 import Environment, FileSystemLoader, StrictUndefined
from markupsafe import Markup
from PIL import Image

HERE = Path(__file__).resolve().parent
REPO = HERE.parent
REPOSITORY = "Licoy/huncrow"
GITHUB = f"https://github.com/{REPOSITORY}"
LICENSE_URL = f"{GITHUB}/blob/main/LICENSE"
AUTHOR = "https://github.com/Licoy"
DEFAULT_BASE_URL = "https://huncrow.com"
SAME_AS = [
    GITHUB,
    "https://github.com/Licoy/scoop-bucket",
    "https://aur.archlinux.org/packages/huncrow-bin",
    "https://aur.archlinux.org/packages/huncrow",
    "https://winstall.app/apps/Licoy.Huncrow",
    "https://pkg.go.dev/github.com/Licoy/huncrow",
]


@dataclass(frozen=True)
class Lang:
    code: str  # BCP 47, also the i18n/<code>.json name
    prefix: str  # URL directory; "" for the default language
    hreflang: tuple[str, ...]
    og_locale: str
    shots: str  # suffix of the docs/<name><shots>.webp screenshots in this language


# Matches Huncrow's built-in locales/ catalogs: en, zh-Hans, zh-Hant.
LANGS = [
    Lang("en", "", ("en",), "en_US", ""),
    Lang("zh-Hans", "zh-hans", ("zh-Hans", "zh-CN", "zh-SG"), "zh_CN", "-zh"),
    Lang("zh-Hant", "zh-hant", ("zh-Hant", "zh-TW", "zh-HK"), "zh_TW", "-zh"),
]
DEFAULT = LANGS[0]


@dataclass(frozen=True)
class Page:
    key: str
    path: str
    template: str
    platform: str | None = None


PLATFORMS = ("macos", "windows", "linux")
PAGES = [
    Page("home", "", "home.html"),
    Page("download", "download/", "download.html"),
    *(Page(f"download-{p}", f"download/{p}/", "download.html", p) for p in PLATFORMS),
]
PAGE = {p.key: p for p in PAGES}

# Release assets matching .github/release-download-notes.sh; {v} is the release version without leading "v".
ASSETS = {
    "mac_arm64": (r"huncrow-{v}-arm64\.dmg", "huncrow-{v}-arm64.dmg"),
    "mac_amd64": (r"huncrow-{v}-amd64\.dmg", "huncrow-{v}-amd64.dmg"),
    "win_setup": (r"huncrow-setup-{v}-amd64\.exe", "huncrow-setup-{v}-amd64.exe"),
    "win_portable": (r"huncrow-{v}-windows-amd64-portable\.zip", "huncrow-{v}-windows-amd64-portable.zip"),
    "win_setup_arm64": (r"huncrow-setup-{v}-arm64\.exe", "huncrow-setup-{v}-arm64.exe"),
    "win_portable_arm64": (r"huncrow-{v}-windows-arm64-portable\.zip", "huncrow-{v}-windows-arm64-portable.zip"),
    "linux_deb": (r"huncrow_{v}_amd64\.deb", "huncrow_{v}_amd64.deb"),
    "linux_rpm": (r"huncrow-{v}-\d+\.x86_64\.rpm", "huncrow-{v}-1.x86_64.rpm"),
    "linux_tar": (r"huncrow-{v}-linux-amd64\.tar\.gz", "huncrow-{v}-linux-amd64.tar.gz"),
    "linux_deb_arm64": (r"huncrow_{v}_arm64\.deb", "huncrow_{v}_arm64.deb"),
    "linux_rpm_arm64": (r"huncrow-{v}-\d+\.aarch64\.rpm", "huncrow-{v}-1.aarch64.rpm"),
    "linux_tar_arm64": (r"huncrow-{v}-linux-arm64\.tar\.gz", "huncrow-{v}-linux-arm64.tar.gz"),
    "install_sh": (r"install\.sh", "install.sh"),
    "sha256sums": (r"SHA256SUMS", "SHA256SUMS"),
}
INSTALLERS = (
    "mac_arm64", "mac_amd64",
    "win_setup", "win_portable", "win_setup_arm64", "win_portable_arm64",
    "linux_deb", "linux_rpm", "linux_tar",
    "linux_deb_arm64", "linux_rpm_arm64", "linux_tar_arm64",
)
OPTIONAL = {"win_setup_arm64", "win_portable_arm64", "linux_deb_arm64", "linux_rpm_arm64", "linux_tar_arm64", "linux_rpm"}
# Screenshots from docs/, keyed as tour.items[].key, and the widths made.
SHOTS = {
    "editor": "editor",
    "git": "source-control",
    "settings": "settings",
    "diff": "diff-viewer",
}
SHOT_WIDTHS = (960, 1600, 2400)
OG_W, OG_H = 1200, 630  # og/<lang>.png, drawn by og.py
PLATFORM_ICONS = {"macos": "apple", "windows": "windows", "linux": "linux"}

# Built-in color themes from internal/colortheme/builtins.go & builtins_palettes.go
# Used for the interactive theme gallery and live demo workbench theming.
THEMES = [
    {
        "id": "huncrow", "name": "Huncrow", "kind": "dual",
        "dark": {"base": "#141517", "chrome": "#0f1012", "elev": "#1d1f22", "line": "#25282c",
                 "text": "#e5e3de", "text2": "#a4a19a", "text3": "#6f6c66", "accent": "#F2A93B", "accentText": "#f5b957",
                 "kw": "#f0a848", "fn": "#7cb7ff", "ty": "#5fd0c0", "str": "#a5d68a", "num": "#f38b7a", "cm": "#6b6e75"},
        "light": {"base": "#fcfbf8", "chrome": "#f4f2ed", "elev": "#ffffff", "line": "#e6e3dc",
                  "text": "#1d1c1a", "text2": "#5d5a54", "text3": "#8f8b83", "accent": "#F2A93B", "accentText": "#9a5c07",
                  "kw": "#b5650b", "fn": "#1f6fd1", "ty": "#0e8a7e", "str": "#3c7f2a", "num": "#c2412d", "cm": "#8a8d93"},
    },
    {
        "id": "tokyo-night", "name": "Tokyo Night", "kind": "dual",
        "dark": {"base": "#1a1b26", "chrome": "#16161e", "elev": "#24283b", "line": "#343b58",
                 "text": "#c0caf5", "text2": "#a9b1d6", "text3": "#818bab", "accent": "#7aa2f7", "accentText": "#9bbaff",
                 "kw": "#bb9af7", "fn": "#7aa2f7", "ty": "#2ac3de", "str": "#9ece6a", "num": "#ff9e64", "cm": "#7984b5"},
        "light": {"base": "#e1e2e7", "chrome": "#d5d6db", "elev": "#edeef2", "line": "#c4c8da",
                  "text": "#3760bf", "text2": "#41558b", "text3": "#596489", "accent": "#2a64b5", "accentText": "#254f98",
                  "kw": "#7847bd", "fn": "#285aa8", "ty": "#00744f", "str": "#485e30", "num": "#965027", "cm": "#596489"},
    },
    {
        "id": "catppuccin", "name": "Catppuccin", "kind": "dual",
        "dark": {"base": "#1e1e2e", "chrome": "#181825", "elev": "#313244", "line": "#45475a",
                 "text": "#cdd6f4", "text2": "#bac2de", "text3": "#9399b2", "accent": "#cba6f7", "accentText": "#cba6f7",
                 "kw": "#cba6f7", "fn": "#89b4fa", "ty": "#f9e2af", "str": "#a6e3a1", "num": "#fab387", "cm": "#9399b2"},
        "light": {"base": "#eff1f5", "chrome": "#e6e9ef", "elev": "#f5f6fa", "line": "#ccd0da",
                  "text": "#4c4f69", "text2": "#5c5f77", "text3": "#6c6f85", "accent": "#8839ef", "accentText": "#752acb",
                  "kw": "#8839ef", "fn": "#1e66f5", "ty": "#9b6400", "str": "#407425", "num": "#a94c13", "cm": "#6c6f85"},
    },
    {
        "id": "gruvbox", "name": "Gruvbox", "kind": "dual",
        "dark": {"base": "#282828", "chrome": "#1d2021", "elev": "#3c3836", "line": "#504945",
                 "text": "#ebdbb2", "text2": "#d5c4a1", "text3": "#a89984", "accent": "#fabd2f", "accentText": "#fabd2f",
                 "kw": "#fb4934", "fn": "#b8bb26", "ty": "#d3869b", "str": "#b8bb26", "num": "#fe8019", "cm": "#a89984"},
        "light": {"base": "#fbf1c7", "chrome": "#f2e5bc", "elev": "#fffae8", "line": "#d5c4a1",
                  "text": "#3c3836", "text2": "#504945", "text3": "#6e6256", "accent": "#9d500e", "accentText": "#9d500e",
                  "kw": "#9d0006", "fn": "#79740e", "ty": "#8f3f71", "str": "#4e641d", "num": "#af3a03", "cm": "#6e6256"},
    },
    {
        "id": "github", "name": "GitHub", "kind": "dual",
        "dark": {"base": "#0d1117", "chrome": "#010409", "elev": "#161b22", "line": "#30363d",
                 "text": "#e6edf3", "text2": "#9da7b3", "text3": "#7d8590", "accent": "#58a6ff", "accentText": "#79c0ff",
                 "kw": "#ff7b72", "fn": "#d2a8ff", "ty": "#f2cc60", "str": "#a5d6ff", "num": "#79c0ff", "cm": "#8b949e"},
        "light": {"base": "#ffffff", "chrome": "#f6f8fa", "elev": "#ffffff", "line": "#d0d7de",
                  "text": "#24292f", "text2": "#57606a", "text3": "#6e7781", "accent": "#0969da", "accentText": "#0969da",
                  "kw": "#cf222e", "fn": "#8250df", "ty": "#953800", "str": "#0a3069", "num": "#0550ae", "cm": "#6e7781"},
    },
    {
        "id": "ayu", "name": "Ayu", "kind": "dual",
        "dark": {"base": "#1f2430", "chrome": "#1a1f29", "elev": "#272d38", "line": "#3f4654",
                 "text": "#cccac2", "text2": "#aaaeb9", "text3": "#8a919e", "accent": "#ffcc66", "accentText": "#ffcc66",
                 "kw": "#ffa759", "fn": "#ffd173", "ty": "#73d0ff", "str": "#d5ff80", "num": "#dfbfff", "cm": "#8a919e"},
        "light": {"base": "#fafafa", "chrome": "#f3f4f5", "elev": "#ffffff", "line": "#e3e6e9",
                  "text": "#575f66", "text2": "#626a72", "text3": "#717983", "accent": "#ff9940", "accentText": "#974606",
                  "kw": "#a14d0b", "fn": "#9a5610", "ty": "#6e552c", "str": "#52730a", "num": "#9e4714", "cm": "#717983"},
    },
    {
        "id": "dracula", "name": "Dracula", "kind": "dark",
        "dark": {"base": "#282a36", "chrome": "#21222c", "elev": "#343746", "line": "#44475a",
                 "text": "#f8f8f2", "text2": "#d7d8ea", "text3": "#a0a9cc", "accent": "#bd93f9", "accentText": "#bd93f9",
                 "kw": "#ff79c6", "fn": "#50fa7b", "ty": "#8be9fd", "str": "#f1fa8c", "num": "#bd93f9", "cm": "#8995c4"},
    },
    {
        "id": "nord", "name": "Nord", "kind": "dark",
        "dark": {"base": "#2e3440", "chrome": "#292e39", "elev": "#3b4252", "line": "#4c566a",
                 "text": "#eceff4", "text2": "#d8dee9", "text3": "#a0a9b8", "accent": "#88c0d0", "accentText": "#88c0d0",
                 "kw": "#81a1c1", "fn": "#88c0d0", "ty": "#8fbcbb", "str": "#a3be8c", "num": "#b48ead", "cm": "#8996ad"},
    },
    {
        "id": "kanagawa", "name": "Kanagawa", "kind": "dark",
        "dark": {"base": "#1f1f28", "chrome": "#16161d", "elev": "#2a2a37", "line": "#363646",
                 "text": "#dcd7ba", "text2": "#c8c093", "text3": "#9c9a89", "accent": "#7e9cd8", "accentText": "#a3b9e4",
                 "kw": "#957fb8", "fn": "#7e9cd8", "ty": "#7aa89f", "str": "#98bb6c", "num": "#d27e99", "cm": "#9c9a89"},
    },
    {
        "id": "rose-pine", "name": "Rosé Pine", "kind": "dual",
        "dark": {"base": "#191724", "chrome": "#151320", "elev": "#26233a", "line": "#393552",
                 "text": "#e0def4", "text2": "#bcb8d1", "text3": "#908caa", "accent": "#c4a7e7", "accentText": "#c4a7e7",
                 "kw": "#c4a7e7", "fn": "#9ccfd8", "ty": "#f6c177", "str": "#eb9088", "num": "#f6c177", "cm": "#908caa"},
        "light": {"base": "#faf4ed", "chrome": "#f2e9e1", "elev": "#fffaf3", "line": "#ded5cf",
                  "text": "#575279", "text2": "#696485", "text3": "#756e87", "accent": "#77558f", "accentText": "#77558f",
                  "kw": "#77558f", "fn": "#286983", "ty": "#86611a", "str": "#9d4e42", "num": "#855b0d", "cm": "#756e87"},
    },
    {
        "id": "vitesse", "name": "Vitesse", "kind": "dual",
        "dark": {"base": "#121212", "chrome": "#0d0d0d", "elev": "#1c1c1c", "line": "#30302e",
                 "text": "#dbd7ca", "text2": "#aba99a", "text3": "#858578", "accent": "#4d9375", "accentText": "#6da98c",
                 "kw": "#5ca88a", "fn": "#80a665", "ty": "#8ea9e0", "str": "#c98a7d", "num": "#8ea9e0", "cm": "#858578"},
        "light": {"base": "#ffffff", "chrome": "#f8f8f8", "elev": "#ffffff", "line": "#e1e1df",
                  "text": "#393a34", "text2": "#575951", "text3": "#6b6f65", "accent": "#1e754f", "accentText": "#1e754f",
                  "kw": "#1e754f", "fn": "#2e765f", "ty": "#305d88", "str": "#a14614", "num": "#25599e", "cm": "#6b6f65"},
    },
    {
        "id": "monokai-pro", "name": "Monokai Pro", "kind": "dark",
        "dark": {"base": "#2d2a2e", "chrome": "#221f22", "elev": "#383539", "line": "#49444a",
                 "text": "#fcfcfa", "text2": "#c1bfc0", "text3": "#a29a9d", "accent": "#ffd866", "accentText": "#ffd866",
                 "kw": "#ff6188", "fn": "#a9dc76", "ty": "#78dce8", "str": "#ffd866", "num": "#ab9df2", "cm": "#a29a9d"},
    },
]

AI_CRAWLERS = (
    "GPTBot", "OAI-SearchBot", "ChatGPT-User", "ClaudeBot", "Claude-SearchBot", "Claude-User",
    "PerplexityBot", "Perplexity-User", "Google-Extended", "Applebot-Extended", "CCBot",
)

VERIFICATION = {
    "google-site-verification": "GOOGLE_SITE_VERIFICATION",
    "msvalidate.01": "BING_SITE_VERIFICATION",
    "baidu-site-verification": "BAIDU_SITE_VERIFICATION",
    "naver-site-verification": "NAVER_SITE_VERIFICATION",
    "yandex-verification": "YANDEX_SITE_VERIFICATION",
}

MONTHS = (
    "January", "February", "March", "April", "May", "June",
    "July", "August", "September", "October", "November", "December",
)


def fail(msg: str) -> None:
    raise SystemExit(f"build.py: {msg}")


# ---------------------------------------------------------------- content


def load_catalogs() -> dict[str, dict]:
    cats = {}
    for lang in LANGS:
        path = HERE / "i18n" / f"{lang.code}.json"
        try:
            cats[lang.code] = json.loads(path.read_text("utf-8"))
        except (OSError, json.JSONDecodeError) as e:
            fail(f"{path.name}: {e}")
    for lang in LANGS[1:]:
        same_shape(cats[DEFAULT.code], cats[lang.code], lang.code)
    return cats


PLACEHOLDER = re.compile(r"\{(\w+)\}")


def same_shape(ref, other, where: str) -> None:
    """Fails unless other has exactly ref's keys, list lengths and placeholders."""
    if isinstance(ref, dict):
        if not isinstance(other, dict) or ref.keys() != other.keys():
            missing = set(ref) - set(other or {})
            extra = set(other or {}) - set(ref) if isinstance(other, dict) else set()
            fail(f"{where}: keys differ from en (missing {sorted(missing)}, extra {sorted(extra)})")
        for k in ref:
            same_shape(ref[k], other[k], f"{where}.{k}")
    elif isinstance(ref, list):
        if not isinstance(other, list) or len(ref) != len(other):
            fail(f"{where}: expected a list of {len(ref)} like en")
        for i, (a, b) in enumerate(zip(ref, other)):
            same_shape(a, b, f"{where}[{i}]")
    elif isinstance(ref, str):
        if not isinstance(other, str) or not other.strip():
            fail(f"{where}: expected a non-empty string")
        if sorted(PLACEHOLDER.findall(ref)) != sorted(PLACEHOLDER.findall(other)):
            fail(f"{where}: placeholders differ from en")


def fill(text: str, **values) -> str:
    return PLACEHOLDER.sub(lambda m: str(values.get(m.group(1), m.group(0))), text)


def format_date(d: dt.date | None, code: str) -> str:
    if d is None:
        return ""
    if code == "en":
        return f"{MONTHS[d.month - 1]} {d.day}, {d.year}"
    return f"{d.year} 年 {d.month} 月 {d.day} 日"


def format_size(n: int | None) -> str:
    return f"{n / 1048576:.1f} MB" if n else ""


# ---------------------------------------------------------------- release


def read_release(path: str | None, strict: bool) -> dict:
    data = None
    if path:
        data = json.loads(Path(path).read_text("utf-8"))
    else:
        req = urllib.request.Request(
            f"https://api.github.com/repos/{REPOSITORY}/releases/latest",
            headers={"Accept": "application/vnd.github+json", "User-Agent": "huncrow-website"},
        )
        token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
        if token:
            req.add_header("Authorization", f"Bearer {token}")
        try:
            with urllib.request.urlopen(req, timeout=15) as r:
                data = json.load(r)
        except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as e:
            if strict:
                fail(f"cannot read the latest release: {e}")
            print(f"warning: cannot read the latest release ({e}); using mygo.json", file=sys.stderr)
    if data is None:
        return fallback_release()

    tag = data["tag_name"]
    version = tag.removeprefix("v")
    escaped_version = re.escape(version)
    assets = {}
    for key, (pattern_tmpl, _) in ASSETS.items():
        pattern = pattern_tmpl.format(v=escaped_version)
        found = [a for a in data.get("assets", []) if re.fullmatch(pattern, a["name"])]
        if not found and key in OPTIONAL:
            continue
        if len(found) != 1:
            fail(f"release {tag}: expected one asset matching {pattern}, found {len(found)}")
        a = found[0]
        assets[key] = {"name": a["name"], "url": a["browser_download_url"], "size": a["size"]}
    published = dt.datetime.fromisoformat(data["published_at"].replace("Z", "+00:00"))
    return {
        "version": version,
        "tag": tag,
        "date": published.date(),
        "url": data["html_url"],
        "assets": assets,
    }


def fallback_release() -> dict:
    v = json.loads((REPO / "mygo.json").read_text("utf-8"))["version"]
    tag = f"v{v}"
    assets = {}
    for key, (_, name) in ASSETS.items():
        fname = name.format(v=v)
        assets[key] = {"name": fname, "url": f"{GITHUB}/releases/download/{tag}/{fname}", "size": None}
    return {"version": v, "tag": tag, "date": None, "url": f"{GITHUB}/releases/tag/{tag}", "assets": assets}


def size_range(release: dict) -> str:
    a = release["assets"]
    sizes = [a[k]["size"] for k in INSTALLERS if k in a and a[k]["size"]]
    if not sizes:
        return "~12 MB"
    lo, hi = math.floor(min(sizes) / 1048576), math.ceil(max(sizes) / 1048576)
    return f"{lo} MB" if lo == hi else f"{lo}–{hi} MB"


def last_modified(release: dict) -> dt.date:
    days = [release["date"]] if release["date"] else []
    try:
        out = subprocess.run(
            ["git", "log", "-1", "--format=%cs", "--", "website"],
            cwd=REPO, capture_output=True, text=True, check=True,
        ).stdout.strip()
        if out:
            days.append(dt.date.fromisoformat(out))
    except (OSError, subprocess.CalledProcessError, ValueError):
        pass
    return max(days) if days else dt.datetime.now(dt.timezone.utc).date()


# ---------------------------------------------------------------- assets

COMMENT_RE = re.compile(r"<!--.*?-->\s*", re.S)
CLASS_ATTR_RE = re.compile(r'\s+class="[^"]*"')
WH_ATTR_RE = re.compile(r'\s+(?:width|height)="[^"]*"')
SVG_UNSAFE_RE = re.compile(r"\bid=|<style|<defs", re.I)
SVG_ROOT_RE = re.compile(r"<svg\b([^>]*)>(.*)</svg>", re.S)
VIEWBOX_RE = re.compile(r'\bviewBox="([^"]+)"')
DROP_SYMBOL_ATTR_RE = re.compile(r'\s+(?:xmlns(?::\w+)?|viewBox|width|height|class|aria-[\w-]+|focusable)="[^"]*"')


def _svg_to_symbol(raw: str, sym_id: str) -> str | None:
    if SVG_UNSAFE_RE.search(raw):
        return None
    m = SVG_ROOT_RE.fullmatch(raw.strip())
    if not m:
        return None
    attrs, inner = m.group(1), m.group(2).strip()
    vb = VIEWBOX_RE.search(attrs)
    if not vb:
        return None
    present = re.sub(r"\s+", " ", DROP_SYMBOL_ATTR_RE.sub("", attrs)).strip()
    body = f"<g {present}>{inner}</g>" if present else inner
    return f'<symbol id="{sym_id}" viewBox="{vb.group(1)}">{body}</symbol>'


@functools.cache
def icon_svg(name: str) -> tuple[str | None, str]:
    for d in (HERE / "icons", REPO / "internal" / "icons" / "svg"):
        p = d / f"{name}.svg"
        if p.exists():
            raw = COMMENT_RE.sub("", p.read_text("utf-8")).strip()
            sym = _svg_to_symbol(raw, f"i-{name}")
            if sym is not None:
                return sym, f'<svg class="i" aria-hidden="true" focusable="false" width="24" height="24"><use href="#i-{name}"/></svg>'
            # Normalize opening <svg ...> tag so our .i class controls sizing cleanly.
            end = raw.find(">")
            head, tail = raw[:end], raw[end:]
            head = CLASS_ATTR_RE.sub("", head)
            head = WH_ATTR_RE.sub("", head)
            head = re.sub(r"\s+", " ", head)
            return None, head.replace("<svg", '<svg class="i" aria-hidden="true" focusable="false" width="24" height="24"', 1) + tail
    fail(f"no icon {name}.svg in website/icons or internal/icons/svg")


@functools.cache
def file_icon_svg(name: str) -> tuple[str | None, str]:
    p = REPO / "internal" / "fileicons" / "svg" / f"{name}.svg"
    if not p.exists():
        fail(f"no file icon {name}.svg in internal/fileicons/svg")
    raw = COMMENT_RE.sub("", p.read_text("utf-8")).strip()
    sym = _svg_to_symbol(raw, f"fi-{name}")
    if sym is not None:
        return sym, f'<svg class="fi" data-fi="{name}" aria-hidden="true" focusable="false" width="16" height="16"><use href="#fi-{name}"/></svg>'
    return None, raw.replace("<svg ", f'<svg class="fi" data-fi="{name}" aria-hidden="true" focusable="false" width="16" height="16" ', 1)


def fingerprint(out: Path, rel: str, data: bytes) -> str:
    stem, _, ext = rel.rpartition(".")
    name = f"{stem}.{hashlib.sha256(data).hexdigest()[:10]}.{ext}"
    (out / name).parent.mkdir(parents=True, exist_ok=True)
    (out / name).write_bytes(data)
    return name


def build_icons(out: Path) -> None:
    src = Image.open(REPO / "resources" / "icon.png").convert("RGBA")
    for size in (32, 192, 512):
        src.resize((size, size), Image.LANCZOS).save(out / f"icon-{size}.png", optimize=True)
    for size in (64,):
        src.resize((size, size), Image.LANCZOS).save(out / f"logo-{size}.png", optimize=True)
    src.save(out / "favicon.ico", sizes=[(16, 16), (32, 32), (48, 48)])
    # Full-bleed apple-touch-icon using the icon's amber fill under the squircle.
    box = src.getchannel("A").point(lambda a: 255 if a > 200 else 0).getbbox()
    fill_px = src.getpixel((src.width // 2, box[1] + 12)) if box else (242, 169, 59, 255)
    tile = Image.new("RGBA", src.size, fill_px)
    tile.alpha_composite(src)
    (tile.crop(box) if box else tile).resize((180, 180), Image.LANCZOS).convert("RGB").save(
        out / "apple-touch-icon.png", optimize=True
    )


def build_screenshots(out: Path) -> dict:
    """Resized WebP copies of the screenshots, keyed by language suffix, then tour key."""
    shots = {}
    (out / "img").mkdir(parents=True, exist_ok=True)
    for suffix in sorted({l.shots for l in LANGS}):
        shots[suffix] = {}
        for key, name in SHOTS.items():
            src = Image.open(REPO / "docs" / f"{name}{suffix}.webp")
            w, h = src.size
            widths = [x for x in SHOT_WIDTHS if x < w] + [w]
            srcset = []
            for width in widths:
                file = f"img/{name}{suffix}-{width}.webp"
                img = src if width == w else src.resize((width, round(h * width / w)), Image.LANCZOS)
                img.save(out / file, "WEBP", quality=82, method=4)
                srcset.append((file, width))
            shots[suffix][key] = {"srcset": srcset, "width": w, "height": h,
                                  "src": srcset[min(1, len(srcset) - 1)][0]}
    return shots


# ---------------------------------------------------------------- site


class Site:
    def __init__(self, base_url: str, out: Path, release: dict, cats: dict):
        self.base_url = base_url.rstrip("/")
        self.base_path = urlsplit(self.base_url).path.rstrip("/")
        self.out = out
        self.release = release
        self.cats = cats
        self.lastmod = last_modified(release)
        self.size_range = size_range(release)
        self.verify = [
            (name, os.environ[var].strip())
            for name, var in VERIFICATION.items()
            if os.environ.get(var, "").strip()
        ]
        self.env = Environment(
            loader=FileSystemLoader(HERE / "templates"),
            autoescape=True,
            undefined=StrictUndefined,
            trim_blocks=True,
            lstrip_blocks=True,
            keep_trailing_newline=True,
        )
        self.env.filters["fill"] = fill
        self.env.globals.update(
            github=GITHUB,
            license_url=LICENSE_URL,
            platforms=PLATFORMS,
            platform_icons=PLATFORM_ICONS,
            format_size=format_size,
            themes=THEMES,
        )

    def icon_helpers(self) -> dict:
        symbols: dict[str, str] = {}

        def use_icon(name: str) -> Markup:
            sym, markup = icon_svg(name)
            if sym is not None:
                symbols.setdefault(f"i-{name}", sym)
            return Markup(markup)

        def use_file_icon(name: str) -> Markup:
            sym, markup = file_icon_svg(name)
            if sym is not None:
                symbols.setdefault(f"fi-{name}", sym)
            return Markup(markup)

        def render_sprite() -> Markup:
            if not symbols:
                return Markup("")
            return Markup(
                '<svg class="icon-sprite" aria-hidden="true" focusable="false"><defs>'
                + "".join(symbols.values())
                + "</defs></svg>"
            )

        return {"icon": use_icon, "file_icon": use_file_icon, "icon_sprite": render_sprite}

    def path(self, page: str | Page, lang: Lang = DEFAULT) -> str:
        page = PAGE[page] if isinstance(page, str) else page
        prefix = f"{lang.prefix}/" if lang.prefix else ""
        return f"{self.base_path}/{prefix}{page.path}"

    def abs(self, path: str) -> str:
        return f"{self.base_url}{path[len(self.base_path):]}" if path.startswith(self.base_path) else path

    def file(self, rel: str) -> str:
        return f"{self.base_path}/{rel}"

    def values(self, lang: Lang | None = None) -> dict:
        r = self.release
        return {
            "version": r["version"],
            "size": self.size_range,
            "date": format_date(r["date"], (lang or DEFAULT).code),
            "year": dt.datetime.now(dt.timezone.utc).year,
        }

    def build(self) -> None:
        if self.out.exists():
            shutil.rmtree(self.out)
        self.out.mkdir(parents=True)
        build_icons(self.out)
        self.shots = build_screenshots(self.out)
        self.css = self.file(
            fingerprint(self.out, "assets/site.css", self.env.get_template("site.css").render().encode())
        )
        self.js = self.file(
            fingerprint(self.out, "assets/site.js", (HERE / "static" / "site.js").read_bytes())
        )
        self.og = self.build_og()
        for lang in LANGS:
            for page in PAGES:
                self.render_page(lang, page)
        self.render_404()
        self.write_seo_files()
        (self.out / ".nojekyll").write_text("")

    def build_og(self) -> dict:
        """Copies the committed og/<lang>.png cards (python3 website/og.py redraws them)."""
        images = {}
        (self.out / "og").mkdir()
        for lang in LANGS:
            src = HERE / "og" / f"{lang.code}.png"
            if not src.exists():
                fail(f"missing og/{src.name}; run python3 website/og.py")
            with Image.open(src) as img:
                if img.size != (OG_W, OG_H):
                    fail(f"og/{src.name} is {img.size[0]}x{img.size[1]}, expected {OG_W}x{OG_H}")
            shutil.copyfile(src, self.out / "og" / src.name)
            images[lang.code] = self.abs(self.file(f"og/{src.name}"))
        return images

    def alternates(self, page: Page) -> list[dict]:
        alts = []
        for lang in LANGS:
            for h in lang.hreflang:
                alts.append({"hreflang": h, "href": self.abs(self.path(page, lang))})
        alts.append({"hreflang": "x-default", "href": self.abs(self.path(page, DEFAULT))})
        return alts

    def site_data(self, lang: Lang, page: Page) -> str:
        t = self.cats[lang.code]
        a = self.release["assets"]
        dl = {k: {"url": a[k]["url"], "size": format_size(a[k]["size"])} for k in INSTALLERS if k in a}
        data = {
            "lang": lang.code,
            "version": self.release["version"],
            "copy": t["copy"],
            "banner": {l.code: {**self.cats[l.code]["banner"], "name": self.cats[l.code]["name"]} for l in LANGS},
            "downloads": dl,
            "cta": t["hero"]["cta_for"],
            "labels": {
                **t["download"]["platforms"]["macos"]["files"],
                **t["download"]["platforms"]["windows"]["files"],
                **t["download"]["platforms"]["linux"]["files"],
            },
            "linuxPage": self.path("download-linux", lang),
            "theme": {"auto": t["nav"]["theme_auto"], "light": t["nav"]["theme_light"], "dark": t["nav"]["theme_dark"]},
        }
        if page.key == "home":
            data["demo"] = {**t["demo"], "logo": self.file("logo-64.png"), "github": GITHUB}
            data["themes"] = THEMES
            data["themeToast"] = t["themes"]["apply_toast"]
            data["lyrics"] = {"play": t["lyrics"]["play"], "pause": t["lyrics"]["pause"]}
            data["perf"] = {"running": t["perf"]["running"], "replay": t["perf"]["replay"]}
        return Markup(script_json(data))

    def render_page(self, lang: Lang, page: Page) -> None:
        t = self.cats[lang.code]
        v = self.values(lang)
        if page.key == "home":
            title, desc = t["meta"]["title"], t["meta"]["description"]
        elif page.platform:
            p = t["download"]["platforms"][page.platform]
            title = fill(t["download"]["for_platform"], platform=p["name"])
            desc = fill(p["description"], **v)
        else:
            title, desc = t["meta"]["download_title"], fill(t["meta"]["download_description"], **v)
        path = self.path(page, lang)
        ctx = {
            "t": t, "lang": lang, "langs": LANGS, "cats": self.cats, "page": page, "v": v,
            "release": self.release, "title": title, "description": desc,
            "canonical": self.abs(path), "alternates": self.alternates(page),
            "url": lambda key, l=lang: self.path(key, l), "file": self.file,
            "lang_url": lambda l, p=page: self.path(p, l),
            "og_image": self.og[lang.code],
            "og_locales": [l.og_locale for l in LANGS if l != lang],
            "css": self.css, "js": self.js, "shots": self.shots[lang.shots], "verify": self.verify,
            "markdown": self.file(f"{lang.prefix + '/' if lang.prefix else ''}index.md") if page.key == "home" else None,
            "jsonld": Markup(script_json(self.jsonld(lang, page, title, desc))),
            "site_data": self.site_data(lang, page),
            **self.icon_helpers(),
        }
        html = self.env.get_template(page.template).render(**ctx)
        dest = self.out / path[len(self.base_path) + 1:] / "index.html"
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_text(html, "utf-8")

    def render_404(self) -> None:
        lang, page = DEFAULT, PAGE["home"]
        t = self.cats[lang.code]
        notfound = {
            l.code: {**self.cats[l.code]["notfound"], "href": self.path("home", l), "prefix": l.prefix}
            for l in LANGS
        }
        html = self.env.get_template("404.html").render(
            t=t, lang=lang, langs=LANGS, cats=self.cats, page=Page("404", "", "404.html"), v=self.values(),
            release=self.release, title=t["meta"]["notfound_title"], description=t["notfound"]["text"],
            canonical=None, alternates=[], url=lambda key, l=lang: self.path(key, l), file=self.file,
            lang_url=lambda l: self.path("home", l), og_image=self.og[lang.code], og_locales=[],
            css=self.css, js=self.js, verify=[], markdown=None, jsonld=None,
            site_data=self.site_data(lang, page), notfound=Markup(script_json(notfound)),
            **self.icon_helpers(),
        )
        (self.out / "404.html").write_text(html, "utf-8")

    def jsonld(self, lang: Lang, page: Page, title: str, desc: str) -> dict:
        t = self.cats[lang.code]
        v = self.values(lang)
        home = self.abs(self.path("home", lang))
        url = self.abs(self.path(page, lang))
        root = self.abs(self.path("home"))
        app = {
            "@type": "SoftwareApplication",
            "@id": f"{root}#software",
            "name": "Huncrow",
            "alternateName": ["Hunger Crow", "Huncrow Code Editor", "Huncrow Editor"],
            "url": home,
            "description": t["meta"]["description"],
            "keywords": t["meta"]["keywords"],
            "applicationCategory": "DeveloperApplication",
            "applicationSubCategory": "Code editor",
            "operatingSystem": "macOS 13+, Windows (x64, Arm64), Linux (x64, Arm64)",
            "softwareVersion": self.release["version"],
            "downloadUrl": self.abs(self.path("download", lang)),
            "installUrl": self.abs(self.path("download", lang)),
            "releaseNotes": self.release["url"],
            "offers": {"@type": "Offer", "price": "0", "priceCurrency": "USD"},
            "isAccessibleForFree": True,
            "license": LICENSE_URL,
            "image": self.abs(self.file("icon-512.png")),
            "screenshot": [self.abs(self.file(s["srcset"][-1][0])) for s in self.shots[lang.shots].values()],
            "featureList": [f"{f['title']}: {f['text']}" for f in t["features"]["items"]],
            "inLanguage": [l.code for l in LANGS],
            "author": {"@id": f"{AUTHOR}#person"},
            "sameAs": SAME_AS,
            "subjectOf": {"@type": "SoftwareSourceCode", "codeRepository": GITHUB, "programmingLanguage": "Go"},
        }
        if self.release["date"]:
            app["dateModified"] = self.release["date"].isoformat()
        webpage = {
            "@type": "WebPage",
            "@id": f"{url}#webpage",
            "url": url,
            "name": title,
            "description": desc,
            "inLanguage": lang.code,
            "isPartOf": {"@id": f"{root}#website"},
            "about": {"@id": f"{root}#software"},
            "dateModified": self.lastmod.isoformat(),
            "primaryImageOfPage": {
                "@type": "ImageObject",
                "url": self.og[lang.code],
                "width": OG_W,
                "height": OG_H,
            },
        }
        graph = [
            {
                "@type": "WebSite",
                "@id": f"{root}#website",
                "url": root,
                "name": "Huncrow",
                "alternateName": ["Huncrow Code Editor", "Huncrow Editor", "Hunger Crow"],
                "description": t["meta"]["description"],
                "inLanguage": [l.code for l in LANGS],
                "publisher": {"@id": f"{AUTHOR}#person"},
            },
            {"@type": "Person", "@id": f"{AUTHOR}#person", "name": "Licoy", "url": AUTHOR},
            app,
            webpage,
        ]
        if page.key == "home":
            graph.append({
                "@type": "FAQPage", "@id": f"{url}#faq", "inLanguage": lang.code,
                "mainEntity": [
                    {"@type": "Question", "name": q["q"],
                     "acceptedAnswer": {"@type": "Answer", "text": fill(q["a"], **v)}}
                    for q in t["faq"]["items"]
                ],
            })
        else:
            crumbs = [(t["nav"]["home"], home), (t["download"]["title"], self.abs(self.path("download", lang)))]
            if page.platform:
                crumbs.append((t["download"]["platforms"][page.platform]["name"], url))
            webpage["breadcrumb"] = {"@id": f"{url}#breadcrumb"}
            graph.append({
                "@type": "BreadcrumbList",
                "@id": f"{url}#breadcrumb",
                "itemListElement": [
                    {"@type": "ListItem", "position": i + 1, "name": n, "item": u}
                    for i, (n, u) in enumerate(crumbs)
                ],
            })
        return {"@context": "https://schema.org", "@graph": graph}

    def write_seo_files(self) -> None:
        lastmod = self.lastmod.isoformat()
        urls = []
        lines = [
            '<?xml version="1.0" encoding="UTF-8"?>',
            '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">',
        ]
        for page in PAGES:
            alts = self.alternates(page)
            for lang in LANGS:
                loc = self.abs(self.path(page, lang))
                urls.append(loc)
                lines.append(f"  <url>\n    <loc>{loc}</loc>\n    <lastmod>{lastmod}</lastmod>")
                lines += [f'    <xhtml:link rel="alternate" hreflang="{a["hreflang"]}" href="{a["href"]}"/>' for a in alts]
                lines.append("  </url>")
        lines.append("</urlset>")
        (self.out / "sitemap.xml").write_text("\n".join(lines) + "\n", "utf-8")

        robots = ["User-agent: *", "Allow: /", ""]
        for bot in AI_CRAWLERS:
            robots += [f"User-agent: {bot}", "Allow: /", ""]
        robots.append(f"Sitemap: {self.abs(self.file('sitemap.xml'))}")
        (self.out / "robots.txt").write_text("\n".join(robots) + "\n", "utf-8")

        key = os.environ.get("INDEXNOW_KEY", "").strip()
        if key:
            if not re.fullmatch(r"[A-Za-z0-9-]{8,128}", key):
                fail("INDEXNOW_KEY must be 8 to 128 letters, digits or dashes")
            (self.out / f"{key}.txt").write_text(key, "utf-8")
            (self.out / "indexnow.json").write_text(
                json.dumps(
                    {
                        "host": urlsplit(self.base_url).hostname,
                        "key": key,
                        "keyLocation": self.abs(self.file(f"{key}.txt")),
                        "urlList": urls,
                    },
                    indent=2,
                ),
                "utf-8",
            )

        manifest = {
            "name": "Huncrow",
            "short_name": "Huncrow",
            "description": self.cats[DEFAULT.code]["meta"]["description"],
            "start_url": self.path("home"),
            "scope": f"{self.base_path}/",
            "display": "browser",
            "background_color": "#141517",
            "theme_color": "#F2A93B",
            "icons": [{"src": self.file(f"icon-{s}.png"), "sizes": f"{s}x{s}", "type": "image/png"} for s in (192, 512)],
        }
        (self.out / "manifest.webmanifest").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), "utf-8")

        for lang in LANGS:
            md = self.markdown(lang)
            (self.out / lang.prefix / "index.md").write_text(md, "utf-8")
        (self.out / "llms.txt").write_text(self.llms(), "utf-8")
        (self.out / "llms-full.txt").write_text(
            self.markdown(DEFAULT) + "\n## Other languages\n\n" + "".join(
                f"- [{self.cats[l.code]['name']}]({self.abs(self.file((l.prefix + '/' if l.prefix else '') + 'index.md'))})\n"
                for l in LANGS[1:]
            ),
            "utf-8",
        )

    def markdown(self, lang: Lang) -> str:
        t = self.cats[lang.code]
        v = self.values(lang)
        f = lambda s: fill(s, **v)
        out = [
            f"# Huncrow\n\n> {t['meta']['description']}\n\n{t['hero']['lead']}\n",
            f"## {t['perf']['title']}\n\n{t['perf']['lead']}\n",
        ]
        out += [f"- **{m['label']}**: {m['num']} {m['unit']} — {m['note']}" for m in t["perf"]["stats"]]
        out.append(f"\n## {t['features']['title']}\n\n{t['features']['lead']}\n")
        for item in t["features"]["items"]:
            out.append(f"### {item['title']}\n\n{item['text']}\n")
            out += [f"- {p}" for p in item["points"]]
            out.append("")
        out.append(f"## {t['glance']['title']}\n")
        out += [f"- **{k}**: {f(val)}" for k, val in t["glance"]["rows"]]
        out.append(f"\n## {t['download']['title']}\n")
        a = self.release["assets"]
        for p in PLATFORMS:
            info = t["download"]["platforms"][p]
            out.append(f"### {info['name']}\n\n{info['req']}\n")
            out += [
                f"- [{label}]({a[k]['url']})" + (f" ({format_size(a[k]['size'])})" if a[k]["size"] else "")
                for k, label in info["files"].items() if k in a
            ]
            out.append("")
        out.append(f"## {t['faq']['title']}\n")
        for q in t["faq"]["items"]:
            out.append(f"### {q['q']}\n\n{f(q['a'])}\n")
        out.append(f"---\n\n- {GITHUB}\n- {f(t['footer']['copyright'])}\n")
        return "\n".join(out).replace("\u200b", "")

    def llms(self) -> str:
        t = self.cats[DEFAULT.code]
        v = self.values()
        a = self.release["assets"]
        out = [f"# Huncrow\n\n> {t['meta']['description']}\n"]
        out += [f"- {k}: {fill(val, **v)}" for k, val in t["glance"]["rows"]]
        out.append(f"- Latest version: {v['version']}")
        out.append("\n## Pages\n")
        for lang in LANGS:
            c = self.cats[lang.code]
            out.append(f"- [{c['name']}]({self.abs(self.path('home', lang))}): {c['meta']['description']}")
        out.append(f"- [Download]({self.abs(self.path('download'))}): {fill(t['meta']['download_description'], **v)}")
        out.append("\n## Downloads\n")
        for p in PLATFORMS:
            info = t["download"]["platforms"][p]
            out += [f"- [{info['name']} {label}]({a[k]['url']})" for k, label in info["files"].items() if k in a]
        out.append(f"- [SHA256SUMS]({a['sha256sums']['url']})")
        out.append("\n## Project\n")
        out.append(f"- [Source code on GitHub]({GITHUB})")
        out.append(f"- [License: GNU AGPL v3.0]({LICENSE_URL})")
        out.append(f"- [Full description in Markdown]({self.abs(self.file('llms-full.txt'))})")
        return "\n".join(out) + "\n"


def script_json(data) -> str:
    return (
        json.dumps(data, ensure_ascii=False, separators=(",", ":"), default=str)
        .replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
    )


def serve(out: Path, port: int) -> None:
    class Handler(http.server.SimpleHTTPRequestHandler):
        def __init__(self, *a, **kw):
            super().__init__(*a, directory=str(out), **kw)

        def send_error(self, code, message=None, explain=None):
            if code == 404 and (out / "404.html").exists():
                body = (out / "404.html").read_bytes()
                self.send_response(404)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            super().send_error(code, message, explain)

    Handler.extensions_map.update({".webmanifest": "application/manifest+json", ".md": "text/markdown; charset=utf-8"})
    http.server.ThreadingHTTPServer.request_queue_size = 128
    with http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler) as httpd:
        print(f"Serving http://127.0.0.1:{port}/ (Ctrl+C to stop)")
        try:
            httpd.serve_forever()
        except KeyboardInterrupt:
            pass


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--base-url", default=os.environ.get("SITE_URL") or DEFAULT_BASE_URL,
                    help="absolute URL the site is served from (env SITE_URL)")
    ap.add_argument("--out", default=str(HERE / "_site"), help="output directory")
    ap.add_argument("--release", help="GitHub release JSON to use instead of fetching the latest")
    ap.add_argument("--strict", action="store_true", help="fail instead of falling back when the release can't be read")
    ap.add_argument("--serve", nargs="?", const=8000, type=int, metavar="PORT",
                    help="build for http://127.0.0.1:PORT and serve it")
    args = ap.parse_args()

    base_url = f"http://127.0.0.1:{args.serve}" if args.serve else args.base_url
    if not re.fullmatch(r"https?://[^/\s]+(/[^\s]*)?", base_url):
        fail(f"--base-url must be an absolute http(s) URL, not {base_url!r}")
    out = Path(args.out).resolve()
    site = Site(base_url, out, read_release(args.release, args.strict), load_catalogs())
    site.build()
    pages = len(LANGS) * len(PAGES)
    print(f"Built {pages} pages in {len(LANGS)} languages for {site.base_url} into {out} (release {site.release['tag']})")
    if args.serve:
        serve(out, args.serve)


if __name__ == "__main__":
    main()
