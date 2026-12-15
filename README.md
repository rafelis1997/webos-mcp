# TV AI Control (`webos-mcp`)

> **On-TV AI Voice Assistant, MCP Server (OAuth 2.1), Embedded Tailscale Funnel, and Full Web Remote & Configuration UI (`/remote`) for rooted LG webOS Smart TVs.**

Runs natively on the TV as a single static 32-bit ARMv7 Go binary (**~11 MB RAM**, **0 external dependencies**, compatible with **webOS 5.x through webOS 11.x / webOS 20–25**). All system integrations are **100% non-destructive** (reversible `mount --bind`, never writing to read-only rootfs partitions).

---

## ✨ Features

### 🎙️ Magic Remote Voice Assistant (Replaces Built-In Alexa Button)
- Press (tap-to-talk with automatic silence detection) or hold the **Alexa button** on your LG Magic Remote to speak commands in Portuguese or English.
- **Built-in Alexa popup is cleanly silenced** via a reversible `mount --bind` on `appLaunch.js` (persists across reboots).
- **Instant Cancel**: Pressing the Alexa button (or Back) while a previous command is running cancels it immediately.
- **60-Second Conversation Memory**: Supports natural follow-ups (*"aumenta mais um pouco"*, *"abre no Prime"*, *"pausa"*).

### 💎 Custom Native-Style TV Overlay (Bottom Bar + Right Side Card)
- **Short confirmations & voice waveform**: Sleek glowing bottom pill with a live 7-bar audio equalizer.
- **Long answers (`>135 chars` or multi-line)**: Automatically opens a **rounded right-side reading card** with large couch-readable typography — dismissible anytime with the **Back** button or by **clicking outside with the Magic Remote cursor** (or scrollable with Up/Down / scroll wheel).

### 🤖 Multi-Provider AI (Bring Your Own Key)
Choose your provider and model right inside `/remote`:
- **Google Gemini** *(recommended for best speed + free tier)*: native audio input directly from the Magic Remote mic! Recommended: `gemini-3.5-flash-lite` or `gemini-2.5-flash-lite`.
- **Anthropic Claude**: full tool-calling + vision support (`claude-haiku-4-5`, `claude-sonnet-4-5`, or custom). *(Tip: also add a free Google or OpenAI key if you want Magic Remote mic transcription routed to Claude.)*
- **OpenAI GPT**: automatic audio transcription (`/v1/audio/transcriptions`) + tool-calling + vision (`gpt-4.1-mini`, `gpt-4o-mini`, `gpt-5-mini`, or custom).

### 📱 Web Remote & Complete Setup UI (`/remote`)
Accessible from your phone or PC on your LAN (`http://<TV-IP>:8765/remote`) or anywhere over HTTPS via Tailscale Funnel (`https://<your-tv>.ts.net/remote`):
- **Control Tab**: Tap-to-talk mic, text commands, 1-tap scene chips (*Cinema, PS5, Night, Audio-Only, Wake PC, What's on screen?*), D-Pad, volume, and media controls.
- **Settings Tab (100% SSH-free configuration)**:
  - AI provider, model picker (+ custom model), and API keys for Google, Claude, and OpenAI (keys are write-only and never echoed back).
  - **Tailscale Funnel**: Enable/disable, set hostname, view live **Login QR / Auth link**, reconnect, or switch accounts.
  - **Voice Dictionary**: Add/remove custom names, streamers, or phonetic aliases (*e.g. `Rakin (sounds like Haquino)`*) — also auto-learns terms you use repeatedly or spell out by voice!
  - **Wake-on-LAN**: Auto-discovers your paired PC from Moonlight (`hosts.ini`), supports manual MAC/broadcast override, and has a 1-tap **Wake PC** test button.
  - **MCP OAuth Pairing & Guardrails**: Generate 6-digit TV pairing PINs, revoke OAuth clients, rotate Bearer token, toggle Pause / Toast / `allow_power_off`, test overlay, and cancel active sleep timers.

### 👁️ Screen Vision Q&A & Live Translation
- Uses hardware `DISPLAY` capture (`com.webos.service.capture/executeOneShot`) so it sees **actual live video + HDMI (PS5/consoles) + UI together** (not a black punch-hole), enriched with live web-app metadata (URL/title/DOM) in ~5 ms.
- Examples: *"Que jogo é esse?"*, *"Quem é esse streamer?"*, *"Traduz o que tá escrito na tela"*, *"Resume o que está passando"*.

### 🌐 Silent Background Web Search & Streaming Lookup
- Runs silently in the background (**never opens the TV browser** or interrupts playback):
  - **Where to Stream (JustWatch)**: *"Em qual streaming tem Interestelar?"* (returns subscription/rent/buy availability + IMDb score + deep link).
  - **Live Weather**: *"Vai chover hoje?"* / *"Como tá o tempo?"* (Open-Meteo with auto city detection).
  - **Currency Rates**: *"Quanto tá o dólar / euro / bitcoin?"* (AwesomeAPI).
  - **General Web, Sports & News**: Bing Search RSS + DuckDuckGo Lite + Google News RSS + Wikipedia in parallel (*"Qual a melhor build pro Gragas no LoL?"*, *"Quando é o próximo jogo do..."*).

### 🚀 Fast App Navigation & Auto First Profile
- **Instant Deep Links**: YouTube (videos, channels, searches), Netflix, Prime Video, Disney+, HBO Max, and Browser.
- **Zero-Cost CDP DOM Navigation**:
  - Automatically selects the **1st profile** on `"Who's watching?"` screens.
  - **Twitch**: Direct channel URL jump (`/<channel>`) in ~3 seconds with 0 extra LLM calls.
  - **Crunchyroll**: Sidebar `Busca` → native input typing → clicks anime → clicks `Continuar / Assistir` directly into playback.
  - **Stremio**: Direct SPA search route (`#/search?search=...`).

### 🎛️ Scenes, Picture Control, Sleep Timer & Wake-on-LAN
- **Scenes**: *"Modo cinema"* (Filmmaker + 60% backlight), *"Modo PS5"* (HDMI 2 + Game mode), *"Modo noite"* (Cinema + 25% backlight + med energy saving + caps loud volume), *"Modo normal"*, *"Modo esportes"*.
- **Picture / Brightness**: *"Bota o brilho em 40"*, *"Diminui um pouco o brilho"*, *"Modo Filmmaker"*, *"Economia de energia média"*.
- **Sleep Timer & Audio-Only**: *"Desliga a TV em 30 minutos"*, *"Apaga a tela em 20 minutos"*, *"Cancela o timer"*, *"Apaga a tela"* / *"Modo só áudio"* (and *"Acende a tela"*).
- **Wake-on-LAN + Moonlight**: *"Abre o PC"* wakes your gaming PC via UDP WoL magic packets (auto-detected from Moonlight's `hosts.ini` or custom MAC) and opens Moonlight (`com.limelight.webos`).

### 🔗 MCP Server (OAuth 2.1) + Embedded Tailscale Funnel
- Exposes **21 MCP tools** at `/mcp` so **ChatGPT**, **Claude**, or any MCP client can control your TV securely over HTTPS using **OAuth 2.1 + Dynamic Client Registration + 6-digit on-TV PIN verification**.
- Exposes `/ask` and `/quick` for **Apple Shortcuts / Apple Watch / Home Assistant** automations.

---

## 🛠️ Step-by-Step Installation & Setup

### Prerequisites
- A **rooted LG webOS Smart TV** (webOS 5.0+ / webOS 20–25) with **Homebrew Channel** installed.
- An API key from at least one supported AI provider:
  - **Google AI Studio** (free tier available, recommended): https://aistudio.google.com/apikey
  - **Anthropic Console**: https://console.anthropic.com/
  - **OpenAI Platform**: https://platform.openai.com/api-keys

---

### Step 1: Install the `.ipk`
- **Via Homebrew Channel**: Search for **TV AI Control** and install.
- **Or manually**: Download `com.github.rafelis1997.webosmcp_<version>_arm.ipk` from [Releases](https://github.com/rafelis1997/webos-mcp/releases/latest) and install using **webOS Dev Manager** or `ares-install`.

---

### Step 2: Start the Background Service on the TV (Zero SSH)
1. Open **TV AI Control** from your TV's app launcher.
2. On first launch, click **Install & Start Service (Root)**.
   - This runs the bundled `scripts/install_service.sh` via Homebrew Channel, installs `/var/lib/webos-mcp/webos-mcp`, sets up the non-destructive Alexa button + overlay bind mounts, registers `/var/lib/webosbrew/init.d/90-webos-mcp` for cold-boot persistence, and starts the daemon immediately.
3. Wait ~3 seconds — the status pill turns green (**MCP ACTIVE**) and a **QR Code** appears on the TV screen.

---

### Step 3: Scan the QR Code & Configure Your AI Key in `/remote`
1. Scan the QR code on your TV screen with your phone camera.
   - It opens `http://<TV-IP>:8765/remote` **already authenticated** (the token is saved in your phone's browser `localStorage`).
2. Tap the **Configurações** (Settings) tab.
3. Under **Inteligência Artificial & Modelos**:
   - Pick your provider (**Google Gemini**, **Claude**, or **OpenAI GPT**).
   - Choose a **lightweight, fast model** (recommended: `gemini-3.5-flash-lite`, `claude-haiku-4-5`, or `gpt-4.1-mini`).
   - Paste your API key and tap **Salvar IA & Chaves**.
4. Tap **Testar Overlay** to confirm the bottom voice bar animates on your TV!
5. Press the **Alexa button** on your Magic Remote and try saying:
   - *"Coloca o volume em 15"*
   - *"Abre o YouTube e procura música lo-fi"*
   - *"Em qual streaming tem Interestelar?"*
   - *"Que jogo ou vídeo está passando agora?"*

---

### Step 4 (Optional): Enable Tailscale Funnel (Access Anywhere & ChatGPT/Claude MCP)
1. Still in `/remote` → **Configurações** → **Tailscale Funnel**:
   - Keep **Ativar Tailscale Funnel embarcado** enabled and pick a hostname (default: `lg-tv`).
   - Tap the **Abrir Link de Autorização Tailscale ↗** link (or scan the QR) to authorize the TV in your Tailscale account.
2. In your [Tailscale Admin Console](https://login.tailscale.com/admin/dns), ensure **MagicDNS** and **HTTPS Certificates** are enabled (and Funnel is permitted in your ACL).
3. Tap **Reconectar Funnel** — once active, your TV gets a permanent public HTTPS URL:
   - Remote & Settings UI: `https://<hostname>.<tailnet>.ts.net/remote`
   - MCP Server (ChatGPT / Claude): `https://<hostname>.<tailnet>.ts.net/mcp`
4. To pair **ChatGPT / Claude MCP**: add the `/mcp` URL as an OAuth MCP connector; when prompted for the 6-digit PIN, read the PIN displayed on the TV (or generate one in `/remote`).

---

## 🧩 Optional Power-User Extras (Included in `deploy/`)

- **Remap Branded Remote Buttons**: [deploy/patch_applaunch.py](deploy/patch_applaunch.py) shows how to remap unused branded buttons (e.g., Globoplay / LG Channels) non-destructively inside `/var/lib/webos-mcp/appLaunch.js`.
- **Reversible webOS Debloat**: [deploy/80-webos-debloat](deploy/80-webos-debloat) trims heavy background preloads/telemetry on webOS 25 (keeping AirPlay, Chromecast, and Home auto-launch intact) with a built-in `--undo` switch.

---

## 📺 Devices Tested

| Model | webOS Version | Firmware | Board | Status |
|---|---|---|---|---|
| **LG 55NANO77SRA** (NanoCell 55") | webOS 25 (core `10.3.2` · Rockhopper) | `33.31.75` | `K8LPN_ATSC_BR` | ✅ Full support (Voice, Overlay, `/remote`, MCP, Tailscale Funnel, Vision Q&A, Navigation) |

> Tested on another rooted LG TV? Feel free to open a PR adding your model to this table!

---

## 🔧 Building from Source

```bash
# 1. Vet & cross-compile static ARMv7 binary for LG webOS TVs
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o build/webos-mcp ./cmd/webos-mcp

# 2. Package self-contained .ipk + Homebrew Channel manifest.json
python3 deploy/pack_ipk.py
```

---

## 🔒 Security, Privacy & Uninstall

- All API keys, OAuth tokens, static Bearer token, and Tailscale node state stay **locally on your TV** in `/var/lib/webos-mcp/` (`0600`).
- All external endpoints (`/mcp`, `/ask`, `/quick`, `/remote/api/*`) require Bearer/OAuth authentication; the localhost admin API (`127.0.0.1:8766`) binds strictly to loopback.
- **To completely uninstall/revert**: uninstall the app from Homebrew Channel (or remove `/var/lib/webosbrew/init.d/90-webos-mcp` and `/var/lib/webos-mcp/` and reboot the TV — because all overrides use `mount --bind`, a reboot restores 100% stock webOS behavior).

---

## 📄 License

[MIT](LICENSE)
