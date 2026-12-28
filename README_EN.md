# 🔥 EmberMesh

[中文](./README.md) | **English**

**Zero-VPS · No-Admin · Zero-Token-Sync · Native Residential IP P2P AI Subscription Quota Mesh & Multi-Agent Workbench**

[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go)](https://go.dev/)
[![Viva UI](https://img.shields.io/badge/UI-Viva%20GPU%20Native-f97316)](https://vivaui.dev/)
[![Tailscale tsnet](https://img.shields.io/badge/Mesh-tsnet%20WireGuard-4B5563)](https://tailscale.com/)
[![License: MIT](https://img.shields.io/badge/License-MIT-22c55e.svg)](./LICENSE)

EmberMesh combines an embedded multi-protocol AI proxy engine ([`CLIProxyAPI/v8`](https://github.com/router-for-me/CLIProxyAPI) SDK, in-process with zero forks) with a rootless userspace P2P encrypted mesh ([`tailscale.com/tsnet`](https://github.com/tailscale/tailscale)), built with [`Viva`](https://github.com/vivaui/viva) (Go native GPU desktop UI: Direct3D 11 on Windows, Metal on macOS, Vulkan on Linux) into a **zero-WebView, single-process, single-binary dual-shell desktop app** (Light / Dark / System themes):

- **EmberMesh Studio (Multi-Agent Workbench)**: Drive Claude Code, Codex, Antigravity, and custom ACP agents side by side in a lightweight native workspace with Git Worktree isolation, per-thread node routing & live hot-switching, diff review, and an integrated PTY terminal.
- **Minimalist Tray Dashboard**: Built for 24/7 home-machine lending or pairing with external IDEs/CLIs, featuring independent per-provider routing, a floating Mini HUD, and instant zero-restart shell switching.

Borrow your home desktop's (or trusted teammate's expiring) AI subscription quota on your work machine with **zero admin privileges and zero personal tokens stored on disk**, while keeping 100% of file edits and tool execution strictly local and sending inference strictly out of the owner's residential IP.

---

## Why EmberMesh?

| Dimension | Traditional Local Account Switchers / VPS Pools | 🔥 EmberMesh (P2P Quota Mesh + Multi-Agent Workbench) |
| :--- | :--- | :--- |
| **Credential Storage** | Tokens must be copied to work laptops or cloud VPS | **Zero Token Sync** — credentials never leave the owner's machine |
| **Outbound IP Fingerprint** | Datacenter or hopping proxy IPs risk subscription bans | **100% Native Residential Egress** from the owner's home broadband |
| **Networking & Privileges** | Requires VPS + domain or admin rights for TUN drivers | Embedded userspace **`tsnet`** — no VPS, no admin, zero exposed LAN ports |
| **Split-Proxy Isolation** | System VPN forces domestic P2P traffic to hairpin abroad | **Split-Proxy**: direct domestic P2P mesh while isolating AI upstream egress |
| **Granular Quota Routing** | One global upstream for every tool and task | **Per-provider routing in Tray + per-thread routing/hot-switch in Studio** with `🔥 Smart Burn` |
| **Lender Sovereignty** | Pools drain accounts indiscriminately | **3-tier lending controls**: `Locked` / `Reserve (e.g. 15%)` / `Expiring-Only` + concurrency cap + **Kill Switch** |

---

## Single-Process Dual-Shell Architecture

EmberMesh ships as a **single executable and single running process** hosting two native UI shells on top of one shared `AppService` kernel. Switch between them with **one click and zero restarts** from the top bar or tray menu; closing the Studio window minimizes cleanly to the system tray without dropping any active borrowed streams.

| Shell | Best For | Highlights |
| :--- | :--- | :--- |
| **EmberMesh Studio**<br>(Multi-Agent Workbench, default / `--studio`) | Parallel coding across multiple agents & worktrees with per-thread quota routing | • Native harnesses for **Claude Code / Codex / Antigravity / Custom ACP**<br>• Shared projects & threads across agents in the sidebar with subtle agent edge-bars and unread completion glow<br>• **Git Worktree isolation** & direct draft composer (choose base branch or direct workspace)<br>• Inline **Unified Node × Model × Quota Selector**: per-thread routing, reasoning effort, **live mid-conversation node hot-switching**, and zero-pollution turn attribution footers<br>• Built-in **Git Diff viewer**, **cross-platform PTY terminal** (`go-pty` + `cvt`), and **`Ctrl+K` / `⌘K` Command Palette** |
| **Minimalist Tray Dashboard**<br>(`--dashboard` / `--tray` / `--silent`) | 24/7 home-machine lending, or staying inside external Codex / Claude Code / Cursor / terminal workflows | • **Per-provider independent routing**: separate node/policy per Codex, Claude, and Antigravity channel<br>• **Auto-detect & import local credentials** and **Antigravity multi-pool quota** (`gemini` / `claude_gpt`) tracking<br>• 4-layer real-time quota attribution (floating Mini HUD, dashboard feed, terminal `statusLine`, tray dot & headers) |

---

## System Architecture

```mermaid
flowchart LR
    STUDIO["EmberMesh Studio Workbench\n(Claude Code / Codex / Antigravity / ACP\nGit Worktree · Diff · PTY Terminal)"]
    AGENTS["External Coding Agents\n(Codex / Claude Code / Gemini CLI / Cursor / OpenCode)"]
    GW["Borrower Local Gateway\n127.0.0.1:17890\nPer-Session /_s/{id} + Per-Provider Routing + ≤32MB Failover"]
    WG["Tailscale WireGuard E2EE\n(Userspace tsnet · Rootless · Direct Domestic P2P)"]
    GUARD["Lender Sovereignty Guard\nWhoIs / Partner HMAC-SHA256\n+ Reserve / Expiring-Only / Concurrency Cap / Kill Switch"]
    CPA["Embedded CLIProxyAPI/v8 SDK\n127.0.0.1:17892\n(uTLS Fingerprint + Protocol Bridge + Quota Sniffer)"]
    UP["OpenAI / Anthropic / Google Upstream APIs"]

    STUDIO -->|"Per-Session HTTP SSE"| GW
    AGENTS -->|"Per-Provider HTTP SSE"| GW
    GW <==>|"E2EE Streaming Passthrough"| WG <==>|"Zero Exposed LAN Ports"| GUARD
    GUARD --> CPA -->|"Home Residential IP / Isolated AI Proxy"| UP
```

---

## Multi-Agent Support Matrix (Studio Native + External Plug-and-Play)

Drive locally installed Agent CLIs directly inside **EmberMesh Studio** (with per-session gateway isolation and **zero changes to your global CLI config files**), or use the tray's one-click **Configure Agent** action and templates in [`integrations/`](./integrations/) (see [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)):

| Agent / Client | Studio Native | External Endpoint | One-Click Setup | Real-Time Quota Attribution | Templates |
| :--- | :---: | :--- | :---: | :--- | :--- |
| **Claude Code** | ✅ Live hot-switch | `/v1/messages` | ✅ Auto-merge | Studio turn footer / terminal `statusLine` / Mini HUD | [`integrations/claude-code`](./integrations/claude-code/) |
| **Codex Desktop & CLI** | ✅ Live hot-switch | `/v1/responses` (WS disabled) | ✅ Auto-write | Studio turn footer / `◱` Mini HUD + activity feed | [`integrations/codex`](./integrations/codex/) |
| **Antigravity / Gemini CLI** | ✅ Live hot-switch | `/v1beta/*` | Env snippet | Studio turn footer / multi-pool quota card / Mini HUD | [`integrations/gemini-cli`](./integrations/gemini-cli/) |
| **Custom ACP Agents** | ✅ Native harness | Per-session `/_s/<id>` | In-app setup | Studio turn footer + topbar Mesh pill | — |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | — | `/v1/chat/completions` | Custom Base URL | `◱` Floating Mini HUD + tray indicator dot | [`integrations/opencode-cursor-cline`](./integrations/opencode-cursor-cline/) |

### Zero-Context-Pollution Quota Attribution
- **Studio Composer Capsule & Turn Footers**: Live node, 5-hour quota bar, and reset countdown right inside the composer; each response displays actual egress node, latency, and failover trail as subtle UI metadata without ever touching prompt context.
- **Floating Mini HUD (`◱`, `292×72`)**: Drag anywhere over your IDE/terminal in Minimalist Tray mode — 🟢 **Local**, 🔵 **Own Remote**, 🟣 **Partner** — with Light / Dark / System theme support.
- **Dashboard Feed, Terminal `statusLine` & Headers**: Read-only `GET /_embermesh/status` powers Claude Code's native `statusLine`; gateway responses include `X-EmberMesh-Node` and `X-EmberMesh-Quota-Source`, paired with a live color-coded tray icon.

---

## Quick Start

1. **Home Desktop (Lender)**:
   - Launch EmberMesh (for 24/7 lending, run `embermesh --dashboard` or `--silent`) and sign in to Tailscale (no admin required).
   - Click `🔑` to sign in with your Codex / Claude / Antigravity subscriptions, or use **local credential auto-detect & import**.
   - If upstream AI APIs require a local proxy, set **Upstream AI Proxy** in `⚙️` (e.g. `socks5://127.0.0.1:7890`) — domestic `tsnet` P2P stays direct.
   - Set lending sovereignty to **`Reserve (15%)`** or **`⏳ Expiring Only`**, and toggle `☕` Keep-Awake.
2. **Work Laptop / Partner Machine (Borrower)**:
   - Run the single-binary EmberMesh (**no AI sign-in required**, zero sensitive tokens written to disk).
   - Devices on the same Tailscale account trust each other automatically; cross-account partners share a **Pairing Secret (HMAC-SHA256)** in `⚙️`.
   - **In EmberMesh Studio**: Add a local Git repository, start a thread, pick a node or **`🔥 Smart Burn`** in the composer's unified Node × Model × Quota selector, and hot-switch nodes mid-conversation anytime.
   - **With External Tools**: Switch to Minimalist Tray mode, set per-provider routing (`Manual` / `Auto Failover` / `🔥 Smart Burn`) independently for Codex, Claude, and Antigravity, and click **Configure Agent**.

> **CLI Launch Flags**: `--studio` (open Studio Workbench), `--dashboard` or `--tray` (open Minimalist Tray), `--silent` or `--minimized` (start minimized to tray).

---

## Build from Source

### Prerequisites
- Go `1.27.4+` (see [`go.mod`](./go.mod))
- **Windows / Linux**: Pure Go (`CGO_ENABLED=0`) — **no Node.js, no C compiler, no WebView2 / WebKitGTK**
- **macOS**: Xcode Command Line Tools (`CGO_ENABLED=1` for Cocoa & Metal, minimum macOS `12.0`)

### Mandatory Build Tags (physically disable Tailscale `logtail` telemetry and trim binary size)

```bash
TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"
```

### Using Taskfile (Recommended)

```bash
task build          # Build unified single binary for current OS (bin/embermesh[.exe])
task run            # Build and launch EmberMesh (defaults to Studio Workbench)
task run:dashboard  # Build and launch directly in Minimalist Tray mode (--dashboard)
task package:darwin # Package bin/EmberMesh.app bundle on macOS
task test           # Run all Go unit, integration, and headless Viva UI tests
task lint           # Run golangci-lint v2 and cross-OS go vet checks
```

### Manual Test & Production Build

```bash
# Run full test suite (including headless Viva UI tests)
go test -v -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./internal/... ./build/windows/patchres/...

# 1. Windows (CGO_ENABLED=0, pure Go build + PE icon resource injection)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh.exe ./cmd/embermesh
go run ./build/windows/patchres bin/embermesh.exe build/windows/icon.ico

# 2. Linux (CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh

# 3. macOS (CGO_ENABLED=1)
CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=12.0 CGO_CFLAGS="-mmacosx-version-min=12.0" CGO_LDFLAGS="-mmacosx-version-min=12.0" \
  go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh
```

---

## Security & Privacy Commitments

- **Zero Exposed LAN Ports**: The local gateway binds strictly to `127.0.0.1`; peer-to-peer listeners exist only inside `tsnet`'s userspace memory stack.
- **Zero-Payload Logging**: Prompts, code snippets, diffs, and model responses are never logged or sent to any telemetry endpoint.
- **Global Config Isolation**: Unless you explicitly trigger the tray's one-click write action, Studio never modifies `~/.codex/`, `~/.claude/`, or `~/.gemini/` global configs.
- **No Tailscale Telemetry**: Builds enforce `ts_omit_logtail` at compile time alongside `Logf: logger.Discard`.

## Documentation Index

*(Detailed design docs are currently written in Chinese.)*

- Product Requirements (Core Mesh & Studio Workbench): [docs/PRD.md](./docs/PRD.md) · [docs/PRD_WORKBENCH.md](./docs/PRD_WORKBENCH.md)
- Technical Specifications (Core Mesh & Studio Workbench): [docs/TECH_SPEC.md](./docs/TECH_SPEC.md) · [docs/TECH_SPEC_WORKBENCH.md](./docs/TECH_SPEC_WORKBENCH.md)
- Viva Native UI Migration Plan & PRD: [docs/PRD_VIVA_MIGRATION.md](./docs/PRD_VIVA_MIGRATION.md) · [docs/PLAN_VIVA_MIGRATION.md](./docs/PLAN_VIVA_MIGRATION.md)
- Multi-Agent Integration & Attribution Guide: [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)
- Contributor & AI Agent Guidelines: [AGENTS.md](./AGENTS.md)

## Acknowledgments

EmberMesh builds on the shoulders of outstanding open-source projects:

- **[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)** (MIT): Embedded multi-protocol translation, isolated OAuth management, uTLS handshakes, and rate-limit header extraction.
- **[Tailscale (`tsnet`)](https://github.com/tailscale/tailscale)** (BSD-3-Clause): Serverless, rootless userspace P2P WireGuard networking (powered by [wireguard-go](https://github.com/WireGuard/wireguard-go) and [gVisor](https://github.com/google/gvisor)).
- **[Viva](https://github.com/vivaui/viva)** (Apache-2.0): Zero-WebView, event-driven native GPU desktop UI and system tray framework in pure Go.
- **[go-pty](https://github.com/aymanbagabas/go-pty)** (MIT) & **[Charm VT (`cvt`)](https://charm.land/cvt)** (MIT): Cross-platform integrated PTY and terminal emulation in Studio.
- **[Chroma](https://github.com/alecthomas/chroma)** (MIT): Pure Go syntax highlighting for Studio code blocks and diffs.
- **[Inter](https://github.com/rsms/inter)** (SIL OFL-1.1): High-legibility UI typography.

See [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md) for the complete list of third-party licenses.

## License

Released under the [MIT](./LICENSE) License. Third-party notices and license texts are documented in [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md).
