#!/usr/bin/env python3
"""Build a self-contained community webOS Homebrew Channel .ipk bundle + manifest.json.

Bundles:
  - TV Companion App (tv-app/: appinfo.json, index.html, app.js, style.css, icons)
  - Static ARMv7 Go daemon binary (build/webos-mcp -> bin/webos-mcp)
  - Custom AI voice overlay (tv-overlay/index.html -> overlay/index.html)
  - Boot init script (deploy/90-webos-mcp -> scripts/90-webos-mcp)
  - Idempotent root installer (deploy/install_service.sh -> scripts/install_service.sh)
  - opkg control + postinst + prerm scripts
  - Homebrew Channel repo manifest JSON (build/org.webosbrew.mcp_manifest.json)
"""

import hashlib
import io
import json
import os
import struct
import sys
import tarfile
import time
import zlib

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
TV_APP = os.path.join(ROOT, sys.argv[1] if len(sys.argv) > 1 else "tv-app")
BUILD = os.path.join(ROOT, "build")


def make_png(size: int) -> bytes:
    """Fallback geometric PNG icon if custom icons are absent."""
    rows = []
    cx, cy = size / 2.0, size / 2.0
    r_outer = size * 0.44
    r_ring = size * 0.30
    r_dot = size * 0.12

    for y in range(size):
        row = bytearray([0])
        for x in range(size):
            dx, dy = x - cx + 0.5, y - cy + 0.5
            dist = (dx * dx + dy * dy) ** 0.5
            if dist <= r_dot or abs(dist - r_ring) <= size * 0.045:
                rgb = (248, 250, 252, 255)
            elif dist <= r_outer:
                t = (x + y) / (2.0 * size)
                rgb = (int(6 + 90 * t), int(182 - 80 * t), int(212 + 29 * t), 255)
            else:
                rgb = (11, 17, 33, 255)
            row.extend(rgb)
        rows.append(bytes(row))

    raw = b"".join(rows)

    def chunk(tag: bytes, data: bytes) -> bytes:
        return (
            struct.pack(">I", len(data))
            + tag
            + data
            + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
        )

    ihdr = struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"IDAT", zlib.compress(raw, 9))
        + chunk(b"IEND", b"")
    )


def ar_entry(name: str, data: bytes) -> bytes:
    mtime = int(time.time())
    header = (
        f"{name:<16}"
        f"{mtime:<12}"
        f"{0:<6}"
        f"{0:<6}"
        f"{'100644':<8}"
        f"{len(data):<10}"
        "`\n"
    ).encode("ascii")
    assert len(header) == 60
    pad = b"\n" if len(data) % 2 == 1 else b""
    return header + data + pad


def add_bytes_to_tar(tar: tarfile.TarFile, arcname: str, content: bytes, mode: int = 0o644) -> int:
    ti = tarfile.TarInfo(name=arcname)
    ti.size = len(content)
    ti.mode = mode
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "root"
    ti.mtime = int(time.time())
    tar.addfile(ti, io.BytesIO(content))
    return len(content)


def add_file_to_tar(tar: tarfile.TarFile, src: str, arcname: str, mode: int | None = None) -> int:
    size = os.path.getsize(src)
    ti = tar.gettarinfo(src, arcname=arcname)
    if mode is not None:
        ti.mode = mode
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "root"
    with open(src, "rb") as fh:
        tar.addfile(ti, fh)
    return size


def build_ipk() -> tuple[str, str]:
    os.makedirs(BUILD, exist_ok=True)

    icon80 = os.path.join(TV_APP, "icon.png")
    icon130 = os.path.join(TV_APP, "largeIcon.png")
    if not os.path.exists(icon80):
        with open(icon80, "wb") as f:
            f.write(make_png(80))
    if not os.path.exists(icon130):
        with open(icon130, "wb") as f:
            f.write(make_png(130))

    with open(os.path.join(TV_APP, "appinfo.json"), "r", encoding="utf-8") as f:
        appinfo = json.load(f)
    app_id = appinfo["id"]
    version = appinfo["version"]

    daemon_bin = os.path.join(BUILD, "webos-mcp")
    overlay_html = os.path.join(ROOT, "tv-overlay", "index.html")
    init_script = os.path.join(ROOT, "deploy", "90-webos-mcp")
    install_script = os.path.join(ROOT, "deploy", "install_service.sh")
    bundled_daemon = os.path.exists(daemon_bin)
    arch = "arm" if bundled_daemon else "all"

    # Build data.tar.gz
    data_buf = io.BytesIO()
    total_size = 0
    app_prefix = f"usr/palm/applications/{app_id}"
    pkg_prefix = f"usr/palm/packages/{app_id}"

    with tarfile.open(fileobj=data_buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
        # 1. TV companion app files
        for dirpath, _, filenames in os.walk(TV_APP):
            for fname in sorted(filenames):
                full = os.path.join(dirpath, fname)
                rel = os.path.relpath(full, TV_APP)
                arcname = f"{app_prefix}/{rel}"
                total_size += add_file_to_tar(tar, full, arcname, 0o644)

        # 2. Bundled ARMv7 daemon binary + overlay + scripts
        if bundled_daemon:
            total_size += add_file_to_tar(tar, daemon_bin, f"{app_prefix}/bin/webos-mcp", 0o755)
        if os.path.exists(overlay_html):
            total_size += add_file_to_tar(tar, overlay_html, f"{app_prefix}/overlay/index.html", 0o644)
        if os.path.exists(init_script):
            total_size += add_file_to_tar(tar, init_script, f"{app_prefix}/scripts/90-webos-mcp", 0o755)
        if os.path.exists(install_script):
            total_size += add_file_to_tar(tar, install_script, f"{app_prefix}/scripts/install_service.sh", 0o755)

        # 3. Standard webOS packageinfo.json
        pkg_info = json.dumps(
            {
                "id": app_id,
                "version": version,
                "app": app_id,
            },
            indent=2,
        ).encode("utf-8")
        total_size += add_bytes_to_tar(tar, f"{pkg_prefix}/packageinfo.json", pkg_info, 0o644)

    data_bytes = data_buf.getvalue()

    # Build control.tar.gz with opkg postinst & prerm hooks for Homebrew Channel
    control_txt = (
        f"Package: {app_id}\n"
        f"Version: {version}\n"
        f"Section: misc\n"
        f"Priority: optional\n"
        f"Architecture: {arch}\n"
        f"Installed-Size: {total_size}\n"
        f"Maintainer: webos-mcp community <local@webosbrew.org>\n"
        f"Description: {appinfo.get('title', app_id)} - AI Voice Assistant, MCP Server, Tailscale Funnel & Remote Config for rooted LG webOS TVs\n"
        f"webOS-Package-Format-Version: 2\n"
        f"webOS-Packager-Version: 0.3.0\n"
    ).encode("utf-8")

    postinst_sh = (
        "#!/bin/sh\n"
        f"SCRIPT=\"/media/developer/apps/usr/palm/applications/{app_id}/scripts/install_service.sh\"\n"
        "[ -x \"$SCRIPT\" ] && sh \"$SCRIPT\" >/tmp/webos-mcp-install.log 2>&1 || true\n"
        "exit 0\n"
    ).encode("utf-8")

    prerm_sh = (
        "#!/bin/sh\n"
        "if [ -f /tmp/webos-mcp.pid ]; then\n"
        "  kill \"$(cat /tmp/webos-mcp.pid 2>/dev/null)\" 2>/dev/null || true\n"
        "fi\n"
        "rm -f /var/lib/webosbrew/init.d/90-webos-mcp\n"
        'overlay="/usr/palm/applications/amazon.alexapr/index.html"\n'
        'handler="/usr/lib/qt5/qml/KeyFilters/appLaunch.js"\n'
        'if [ "$overlay" -ef /var/lib/webos-mcp/overlay.html ]; then\n'
        '  umount "$overlay" || exit 1\n'
        "fi\n"
        'if [ "$handler" -ef /var/lib/webos-mcp/appLaunch.js ]; then\n'
        '  umount "$handler" || exit 1\n'
        "  systemctl restart surface-manager-daemon.service || exit 1\n"
        "fi\n"
        "exit 0\n"
    ).encode("utf-8")

    ctrl_buf = io.BytesIO()
    with tarfile.open(fileobj=ctrl_buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
        add_bytes_to_tar(tar, "control", control_txt, 0o644)
        add_bytes_to_tar(tar, "postinst", postinst_sh, 0o755)
        add_bytes_to_tar(tar, "prerm", prerm_sh, 0o755)
    ctrl_bytes = ctrl_buf.getvalue()

    ipk_filename = f"{app_id}_{version}_{arch}.ipk"
    out_path = os.path.join(BUILD, ipk_filename)
    with open(out_path, "wb") as f:
        f.write(b"!<arch>\n")
        f.write(ar_entry("debian-binary", b"2.0\n"))
        f.write(ar_entry("control.tar.gz", ctrl_bytes))
        f.write(ar_entry("data.tar.gz", data_bytes))

    # Generate Homebrew Channel repository manifest.json
    sha256 = hashlib.sha256(open(out_path, "rb").read()).hexdigest()
    manifest = {
        "id": app_id,
        "version": version,
        "type": "web",
        "title": appinfo.get("title", "TV AI Control"),
        "appDescription": "On-TV AI voice assistant (Google Gemini, Anthropic Claude, OpenAI GPT), MCP server, embedded Tailscale Funnel, and full web remote & settings UI (/remote) for rooted LG webOS TVs.",
        "iconUri": "https://raw.githubusercontent.com/rafelis1997/webos-mcp/main/tv-app/icon160.png",
        "sourceUrl": "https://github.com/rafelis1997/webos-mcp",
        "rootRequired": True,
        "ipkUrl": ipk_filename,
        "ipkHash": {
            "sha256": sha256,
        },
    }
    manifest_path = os.path.join(BUILD, f"{app_id}.manifest.json")
    with open(manifest_path, "w", encoding="utf-8") as mf:
        json.dump(manifest, mf, indent=2)
        mf.write("\n")

    return out_path, manifest_path


if __name__ == "__main__":
    ipk, manifest = build_ipk()
    size_mb = os.path.getsize(ipk) / (1024 * 1024)
    print(f"Built self-contained IPK: {ipk} ({size_mb:.2f} MB)")
    print(f"Built Homebrew manifest:  {manifest}")
