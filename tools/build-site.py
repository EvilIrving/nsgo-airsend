#!/usr/bin/env python3
"""Static multilingual SEO pre-renderer and release checksum synchronizer for AirSend site/."""

from __future__ import annotations

import argparse
import hashlib
import html
import json
import re
from pathlib import Path

BASE_URL = "https://airsend.onecat.work"

# (dict_key, html_lang, hreflang, url_prefix)
LOCALES = [
    ("zh-CN", "zh-CN", "zh-Hans", ""),
    ("zh-TW", "zh-TW", "zh-Hant", "zh-tw"),
    ("en", "en", "en", "en"),
    ("ja", "ja", "ja", "ja"),
    ("ko", "ko", "ko", "ko"),
    ("de", "de", "de", "de"),
    ("fr", "fr", "fr", "fr"),
    ("es", "es", "es", "es"),
]

# Mapping from data-key in site/index.html to (site download filename, release artifact suffix)
ARTIFACT_MAP = {
    "macos_arm64": ("AirSend-macos-arm64.dmg", "macos-arm64.dmg"),
    "macos_x64": ("AirSend-macos-x64.dmg", "macos-x64.dmg"),
    "windows_x64": ("AirSend-windows-x64-setup.exe", "windows-x64-setup.exe"),
    "android_arm64": ("AirSend-android-arm64.apk", "android-arm64.apk"),
    "linux_deb": ("AirSend-linux-x64.deb", "linux-x64.deb"),
    "linux_appimage": ("AirSend-linux-x64.AppImage", "linux-x64.AppImage"),
    "linux_arch": ("AirSend-linux-x64.pkg.tar.gz", "linux-x64.pkg.tar.gz"),
}


def read_version(repo_root: Path) -> str:
    nsgo_yaml = (repo_root / "nsgo.yaml").read_text(encoding="utf-8")
    m = re.search(r"^version:\s*(\S+)", nsgo_yaml, re.M)
    return m.group(1) if m else "1.1.0"


def parse_js_dict(html_src: str) -> dict[str, dict[str, str]]:
    start_m = re.search(r"var\s+dict\s*=\s*\{", html_src)
    if not start_m:
        raise RuntimeError("Could not find 'var dict = {' in HTML")
    pos = start_m.end() - 1
    depth = 0
    in_str = False
    esc = False
    end = pos
    for i in range(pos, len(html_src)):
        ch = html_src[i]
        if in_str:
            if esc:
                esc = False
            elif ch == "\\":
                esc = True
            elif ch == '"':
                in_str = False
        else:
            if ch == '"':
                in_str = True
            elif ch == "{":
                depth += 1
            elif ch == "}":
                depth -= 1
                if depth == 0:
                    end = i + 1
                    break
    block = html_src[pos:end]
    # Quote bare identifier keys like `en:` or `title:` into valid JSON `"en":`
    json_ready = re.sub(r'(?m)^(\s*)([A-Za-z_][A-Za-z0-9_]*)\s*:', r'\1"\2":', block)
    return json.loads(json_ready)


def sync_checksums_into_root_index(index_path: Path, releases_dir: Path, version: str) -> int:
    if not releases_dir.exists():
        return 0
    src = index_path.read_text(encoding="utf-8")
    updated = 0
    for data_key, (site_fname, suffix) in ARTIFACT_MAP.items():
        cand = releases_dir / f"airsend-{version}-{suffix}"
        if not cand.exists():
            continue
        size_mb = cand.stat().st_size / (1024 * 1024)
        sha = hashlib.sha256(cand.read_bytes()).hexdigest()
        pattern = re.compile(
            rf'(<div class="dl-row" data-key="{re.escape(data_key)}">.*?<div class="dl-meta">)'
            rf'[^<]*'
            rf'(</div>.*?data-sha=")[0-9a-fA-F]+(")',
            re.S,
        )
        new_src, n = pattern.subn(
            rf"\g<1>{site_fname} · {size_mb:.1f} MB\g<2>{sha}\g<3>",
            src,
            count=1,
        )
        if n:
            src = new_src
            updated += 1
    if updated:
        index_path.write_text(src, encoding="utf-8")
    return updated


def strip_seo_block(src: str) -> str:
    return re.sub(r"\n?\s*<!-- SEO_HEAD_START -->.*?<!-- SEO_HEAD_END -->", "", src, flags=re.S)


def build_seo_head(page_kind: str, cur_prefix: str, d: dict[str, str], version: str, is_sub: bool) -> str:
    lines = ["  <!-- SEO_HEAD_START -->"]
    suffix = "privacy.html" if page_kind == "privacy" else ""
    for _, _, hreflang, prefix in LOCALES:
        if prefix:
            url = f"{BASE_URL}/{prefix}/{suffix}"
        else:
            url = f"{BASE_URL}/{suffix}"
        lines.append(f'  <link rel="alternate" hreflang="{hreflang}" href="{url}" />')
    default_url = f"{BASE_URL}/en/{suffix}"
    lines.append(f'  <link rel="alternate" hreflang="x-default" href="{default_url}" />')

    if page_kind == "index":
        cur_url = f"{BASE_URL}/{cur_prefix}/" if cur_prefix else f"{BASE_URL}/"
        ld = {
            "@context": "https://schema.org",
            "@type": "SoftwareApplication",
            "name": "AirSend",
            "alternateName": d.get("brand", "AirSend"),
            "url": cur_url,
            "image": f"{BASE_URL}/assets/og-1200x630.png",
            "description": d.get("desc", ""),
            "applicationCategory": "UtilitiesApplication",
            "operatingSystem": "macOS, Windows, Linux, iOS, iPadOS, Android",
            "softwareVersion": version,
            "license": "https://opensource.org/licenses/MIT",
            "installUrl": "https://apps.apple.com/app/id6852307996",
            "downloadUrl": f"{BASE_URL}/#downloads",
            "offers": {
                "@type": "Offer",
                "price": "0",
                "priceCurrency": "USD",
            },
        }
        ld_json = json.dumps(ld, ensure_ascii=False)
        lines.append(f'  <script type="application/ld+json">{ld_json}</script>')

    if is_sub:
        lang_key = next(k for k, _, _, p in LOCALES if p == cur_prefix)
        lines.append(f'  <script>window.__AIRSEND_PAGE_LANG__ = "{lang_key}";</script>')
    lines.append("  <!-- SEO_HEAD_END -->")
    return "\n".join(lines)


def render_localized_html(
    template: str,
    page_kind: str,
    lang_key: str,
    html_lang: str,
    prefix: str,
    d: dict[str, str],
    version: str,
) -> str:
    is_sub = bool(prefix)
    out = strip_seo_block(template)

    out = re.sub(r'<html lang="[^"]+">', f'<html lang="{html_lang}">', out, count=1)
    if "title" in d:
        out = re.sub(r"<title>.*?</title>", f"<title>{html.escape(d['title'])}</title>", out, count=1)

    desc_val = d.get("desc") or d.get("pLead") or ""
    if desc_val:
        if 'meta name="description"' in out:
            out = re.sub(
                r'<meta name="description" content="[^"]*"\s*/>',
                f'<meta name="description" content="{html.escape(desc_val, quote=True)}" />',
                out,
                count=1,
            )
        else:
            out = out.replace(
                "</title>",
                f'</title>\n  <meta name="description" content="{html.escape(desc_val, quote=True)}" />',
                1,
            )

    suffix = "privacy.html" if page_kind == "privacy" else ""
    cur_url = f"{BASE_URL}/{prefix}/{suffix}" if prefix else f"{BASE_URL}/{suffix}"
    if 'rel="canonical"' in out:
        out = re.sub(r'<link rel="canonical" href="[^"]*"\s*/>', f'<link rel="canonical" href="{cur_url}" />', out, count=1)
    else:
        out = out.replace("</title>", f'</title>\n  <link rel="canonical" href="{cur_url}" />', 1)

    if 'property="og:title"' in out:
        out = re.sub(
            r'<meta property="og:title" content="[^"]*"\s*/>',
            f'<meta property="og:title" content="{html.escape(d.get("title", "AirSend"), quote=True)}" />',
            out,
            count=1,
        )
    if 'property="og:description"' in out and desc_val:
        out = re.sub(
            r'<meta property="og:description" content="[^"]*"\s*/>',
            f'<meta property="og:description" content="{html.escape(desc_val, quote=True)}" />',
            out,
            count=1,
        )
    if 'property="og:url"' in out:
        out = re.sub(r'<meta property="og:url" content="[^"]*"\s*/>', f'<meta property="og:url" content="{cur_url}" />', out, count=1)

    # Pre-fill static text for every element carrying data-i18n="key"
    def repl_i18n(m: re.Match[str]) -> str:
        open_tag, key, old_inner, close_tag = m.group(1), m.group(2), m.group(3), m.group(4)
        if key in d:
            return f"{open_tag}{html.escape(d[key])}{close_tag}"
        return m.group(0)

    out = re.sub(
        r'(<([a-zA-Z0-9]+)\b[^>]*\bdata-i18n="([A-Za-z0-9_]+)"[^>]*>)([^<]*)(</\2>)',
        lambda m: f"{m.group(1)}{html.escape(d[m.group(3)])}{m.group(5)}" if m.group(3) in d else m.group(0),
        out,
    )

    if page_kind == "index":
        if "dlMacArm" in d:
            out = re.sub(
                r'(<span id="primaryDownloadLabel">)[^<]*(</span>)',
                rf"\g<1>{html.escape(d['dlMacArm'])}\g<2>",
                out,
                count=1,
            )
        if "agentPrompt" in d:
            out = re.sub(
                r'(<pre class="agent-prompt" id="agentPrompt">)[^<]*(</pre>)',
                rf"\g<1>{html.escape(d['agentPrompt'])}\g<2>",
                out,
                count=1,
            )

    # Ensure clean <option value="..."> tags for unit tests and adjust relative paths for subdirs
    out = re.sub(r'(<option value="[^"]+") selected>', r"\1>", out)
    if is_sub:
        out = re.sub(r'(href|src)="(assets/|styles\.css|download/)', r'\1="../\2', out)
        out = out.replace('href: "download/', 'href: "../download/')

    seo_head = build_seo_head(page_kind, prefix, d, version, is_sub=is_sub)
    out = out.replace("</head>", f"{seo_head}\n</head>", 1)
    return out


def write_sitemap(site_dir: Path) -> None:
    lines = [
        '<?xml version="1.0" encoding="UTF-8"?>',
        '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">',
    ]
    for page_suffix, prio, freq in [("", "1.0", "weekly"), ("privacy.html", "0.5", "monthly")]:
        alternates = []
        for _, _, hreflang, prefix in LOCALES:
            u = f"{BASE_URL}/{prefix}/{page_suffix}" if prefix else f"{BASE_URL}/{page_suffix}"
            alternates.append((hreflang, u))
        alternates.append(("x-default", f"{BASE_URL}/en/{page_suffix}"))

        for _, _, _, prefix in LOCALES:
            loc = f"{BASE_URL}/{prefix}/{page_suffix}" if prefix else f"{BASE_URL}/{page_suffix}"
            lines.append("  <url>")
            lines.append(f"    <loc>{loc}</loc>")
            for hl, hu in alternates:
                lines.append(f'    <xhtml:link rel="alternate" hreflang="{hl}" href="{hu}" />')
            lines.append(f"    <changefreq>{freq}</changefreq>")
            lines.append(f"    <priority>{prio}</priority>")
            lines.append("  </url>")
    lines.append("</urlset>\n")
    (site_dir / "sitemap.xml").write_text("\n".join(lines), encoding="utf-8")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--repo", default=str(Path(__file__).resolve().parents[1]))
    ap.add_argument("--releases-dir", default="dist/releases")
    args = ap.parse_args()

    repo = Path(args.repo).resolve()
    site_dir = repo / "site"
    version = read_version(repo)
    rel_dir = (repo / args.releases_dir).resolve()

    index_path = site_dir / "index.html"
    privacy_path = site_dir / "privacy.html"

    synced = sync_checksums_into_root_index(index_path, rel_dir, version)

    idx_tpl = index_path.read_text(encoding="utf-8")
    prv_tpl = privacy_path.read_text(encoding="utf-8")
    idx_dicts = parse_js_dict(idx_tpl)
    prv_dicts = parse_js_dict(prv_tpl)

    for lang_key, html_lang, _, prefix in LOCALES:
        target_dir = site_dir / prefix if prefix else site_dir
        target_dir.mkdir(parents=True, exist_ok=True)
        idx_out = render_localized_html(idx_tpl, "index", lang_key, html_lang, prefix, idx_dicts[lang_key], version)
        prv_out = render_localized_html(prv_tpl, "privacy", lang_key, html_lang, prefix, prv_dicts[lang_key], version)
        (target_dir / "index.html").write_text(idx_out, encoding="utf-8")
        (target_dir / "privacy.html").write_text(prv_out, encoding="utf-8")

    write_sitemap(site_dir)
    print(f"Built 8-locale static site (version={version}, synced_artifacts={synced}, urls=16)")


if __name__ == "__main__":
    main()
