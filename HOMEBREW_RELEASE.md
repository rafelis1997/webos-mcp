# TV AI Control (`org.webosbrew.mcp`) — Homebrew Channel Bundle

Self-contained `.ipk` bundle for rooted LG webOS Smart TVs (ARMv7) featuring:

- **On-TV AI Voice Assistant** on the Magic Remote Alexa button (floating bottom pill + right-side reading card for long answers)
- **Multi-Provider AI Support**: **Google Gemini**, **Anthropic Claude**, and **OpenAI GPT** with selectable lightweight/fast models
- **Full Web Remote & Settings UI (`/remote`)**: configure API keys, model, Tailscale Funnel, Voice Dictionary, Wake-on-LAN, Sleep Timer, MCP OAuth pairing, and guardrails directly from your phone or PC
- **Embedded Tailscale Funnel** (HTTPS access for ChatGPT/Claude MCP, Apple Watch / Shortcuts, and `/remote` anywhere)
- **Zero-Cost Screen Vision Q&A, Live Background Web Search & JustWatch Streaming Lookup**

## Build the `.ipk` Bundle

```bash
# 1. Cross-compile static ARMv7 Go binary
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o build/webos-mcp ./cmd/webos-mcp

# 2. Pack self-contained .ipk + Homebrew Channel manifest.json
python3 deploy/pack_ipk.py
```

Outputs:
- `build/org.webosbrew.mcp_0.3.0_arm.ipk` (includes TV app, ARMv7 daemon, voice overlay, boot init script, and root installer)
- `build/org.webosbrew.mcp_manifest.json` (ready for Homebrew Channel repo / GitHub Releases)

## Install on a Rooted LG webOS TV

1. Install `org.webosbrew.mcp_0.3.0_arm.ipk` using **webOS Dev Manager**, **Homebrew Channel**, or `ares-install`.
2. Open **TV AI Control** on the TV.
3. On first launch, press **Install & Start Service (Root)** (runs `scripts/install_service.sh` via Homebrew Channel — no SSH required).
4. Scan the QR code shown on the TV screen with your phone to open `/remote` already logged in, configure your **Google / Claude / OpenAI API key** and **Tailscale Funnel**, and start using voice control!
