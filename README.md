# TV AI Control (`webos-mcp`)

On-TV **AI Voice Assistant**, **MCP Server (OAuth 2.1)**, **Embedded Tailscale Funnel**, and **Web Remote & Full Settings UI (`/remote`)** running natively on rooted LG webOS Smart TVs (~11 MB RAM, static ARMv7 Go binary).

## Features

- **Magic Remote Voice Assistant**: Replaces the built-in Alexa button non-destructively (via `mount --bind`) with a custom glowing bottom pill + right-side reading card for longer answers (dismissible with Back or clicking outside with the Magic Remote cursor).
- **Multi-Provider AI**: Configure API keys and pick models for **Google Gemini** (native voice audio + free tier via `gemini-3.5-flash-lite`), **Anthropic Claude**, or **OpenAI GPT** directly from `/remote`.
- **Full Web Remote & Settings UI (`/remote`)**: Configure AI provider/keys/models, Tailscale Funnel (with live QR/auth URL), Voice Dictionary, Wake-on-LAN, Sleep Timer, MCP OAuth pairing PINs, and safety toggles from your phone or PC — no SSH required.
- **Zero-Cost App Navigation**: Deep links for YouTube, Netflix, Prime Video, Disney+, HBO Max + fast CDP DOM navigation (auto-selects 1st profile, direct Twitch channel jump, Crunchyroll & Stremio search).
- **Screen Vision Q&A & Live Translation**: Hardware `DISPLAY` capture (works over Twitch, YouTube, PS5/HDMI, and TV apps) enriched with live web-app metadata.
- **Silent Background Web Search**: Live weather, currency rates, streaming availability (JustWatch), news, Wikipedia, and organic web search without opening a browser.
- **Scenes, Picture Control, Sleep Timer & Wake-on-LAN**: Voice presets (*Cinema*, *PS5*, *Night*, *Audio-Only*), sleep timer, and zero-config Wake-on-LAN auto-discovered from Moonlight.
- **MCP Server + Embedded Tailscale Funnel**: Connect ChatGPT, Claude, or Apple Shortcuts over HTTPS with 6-digit TV PIN OAuth pairing.

## Installation (Rooted LG webOS TV)

1. Download `com.github.rafelis1997.webosmcp_<version>_arm.ipk` from [GitHub Releases](https://github.com/rafelis1997/webos-mcp/releases/latest) (or install via **webOS Homebrew Channel**).
2. Install via **Homebrew Channel**, **webOS Dev Manager**, or `ares-install`.
3. Open **TV AI Control** on the TV and press **Install & Start Service (Root)** on first launch.
4. Scan the QR code shown on the TV screen with your phone to open `/remote` already logged in, paste your API key (we recommend a fast, lightweight model such as `gemini-3.5-flash-lite`, `claude-haiku-4-5`, or `gpt-4.1-mini`), and optionally authorize Tailscale Funnel.

## Building from Source

```bash
# Cross-compile static ARMv7 binary for LG webOS TVs
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o build/webos-mcp ./cmd/webos-mcp

# Package self-contained Homebrew .ipk + manifest.json
python3 deploy/pack_ipk.py
```

## Requirements & Safety

- Rooted LG webOS TV (webOS 5.0+ / webOS 22–25 tested) with Homebrew Channel.
- Strictly non-destructive: never writes to read-only rootfs partitions (all system overrides use reversible `mount --bind`).
- API keys, tokens, and Tailscale state are stored locally on the TV in `/var/lib/webos-mcp/` (`0600`).

## License

[MIT](LICENSE)
