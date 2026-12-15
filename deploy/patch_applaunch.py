#!/usr/bin/env python3
"""Idempotently patch /var/lib/webos-mcp/appLaunch.js on LG webOS 25:
1. Suppress built-in Alexa button (WebOS.Key_webOS_ALEXA) so webos-mcp handles voice.
2. Remap Globoplay button (WebOS.Key_webOS_Globoplay) -> YouTube (youtube.leanback.v4).
3. Remap LG Channels button (WebOS.Key_webOS_LGChannels) -> Twitch (tv.twitch.tv.starshot.lg).
"""
import sys
from pathlib import Path

REMAP_MARKER = "// webos-mcp custom button remaps"
REMAP_BLOCK = """    // webos-mcp custom button remaps
    if (key === WebOS.Key_webOS_Globoplay) {
        if (pressed && !autoRepeat && access.keyAction.launchApp) {
            if (nudgeView.visible) nudgeView.close();
            applicationManager.checkLaunch("youtube.leanback.v4", "{}", true, true);
        }
        return KeyPolicy.Accepted;
    }
    if (key === WebOS.Key_webOS_LGChannels) {
        if (pressed && !autoRepeat && access.keyAction.launchApp) {
            if (nudgeView.visible) nudgeView.close();
            applicationManager.checkLaunch("tv.twitch.tv.starshot.lg", "{}", true, true);
        }
        return KeyPolicy.Accepted;
    }
"""

def main():
    path = Path(sys.argv[1] if len(sys.argv) > 1 else "/var/lib/webos-mcp/appLaunch.js")
    text = path.read_text(encoding="utf-8")

    # 1. Ensure Alexa button suppression
    alexa_case = "        case WebOS.Key_webOS_ALEXA:\n"
    alexa_patch = "        case WebOS.Key_webOS_ALEXA:\n            return KeyPolicy.Accepted; // webos-mcp\n"
    if "return KeyPolicy.Accepted; // webos-mcp" not in text:
        if alexa_case not in text:
            raise SystemExit("ERROR: case WebOS.Key_webOS_ALEXA not found")
        text = text.replace(alexa_case, alexa_patch, 1)

    # 2. Ensure Globoplay -> YouTube and LG Channels -> Twitch remaps
    anchor = "    powerOnReason = getPowerOnReason(key);\n"
    if REMAP_MARKER in text:
        # Replace existing remap block cleanly up to anchor
        start = text.index("    " + REMAP_MARKER)
        end = text.index(anchor, start)
        text = text[:start] + REMAP_BLOCK + text[end:]
    else:
        if anchor not in text:
            raise SystemExit("ERROR: handleCPHotkeys anchor not found")
        text = text.replace(anchor, REMAP_BLOCK + anchor, 1)

    path.write_text(text, encoding="utf-8")
    print("Patched successfully:", path)

if __name__ == "__main__":
    main()
