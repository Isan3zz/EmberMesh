<div align="center">

<img src="./build/linux/icons/256x256.png" width="88" height="88" alt="EmberMesh Logo" />

<h1>EmberMesh</h1>

<p>
  <strong>P2P AI Subscription Quota Mesh &amp; Native Multi-Agent Workbench in Pure Go</strong><br />
  <sub>Zero VPS · Rootless · Zero Token Sync · Native Residential IP · Zero-WebView GPU Desktop</sub>
</p>

<p>
  <a href="https://github.com/Isan3zz/EmberMesh/actions/workflows/build.yml"><img src="https://img.shields.io/github/actions/workflow/status/Isan3zz/EmberMesh/build.yml?style=flat-square&label=build&color=22c55e" alt="Build Status" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27%2B-18181b?style=flat-square&logo=go&logoColor=00ADD8" alt="Go 1.27+" /></a>
  <a href="https://vivaui.dev/"><img src="https://img.shields.io/badge/UI-Viva%20GPU%20Native-18181b?style=flat-square&labelColor=18181b&color=f97316" alt="Viva GPU Native" /></a>
  <a href="https://tailscale.com/"><img src="https://img.shields.io/badge/Mesh-tsnet%20WireGuard-18181b?style=flat-square" alt="Tailscale tsnet" /></a>
  <img src="https://img.shields.io/badge/Platform-Windows%20%C2%B7%20macOS%20%C2%B7%20Linux-18181b?style=flat-square" alt="Platforms" />
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-18181b?style=flat-square" alt="MIT License" /></a>
</p>

<p>
  <a href="./README.md">中文</a> &nbsp;·&nbsp; <strong>English</strong>
</p>

<p>
  <a href="#dual-shell-architecture">Dual-Shell</a> &nbsp;·&nbsp;
  <a href="#why-embermesh">Why EmberMesh</a> &nbsp;·&nbsp;
  <a href="#architecture">Architecture</a> &nbsp;·&nbsp;
  <a href="#multi-agent-ecosystem">Agents</a> &nbsp;·&nbsp;
  <a href="#quick-start">Quick Start</a> &nbsp;·&nbsp;
  <a href="#build-from-source">Build</a>
</p>

</div>

---

EmberMesh bundles an embedded [`CLIProxyAPI/v8`](https://github.com/router-for-me/CLIProxyAPI) multi-protocol engine and a rootless [`tailscale.com/tsnet`](https://github.com/tailscale/tailscale) encrypted P2P mesh into a single native binary powered by [`Viva`](https://github.com/vivaui/viva) GPU rendering (Direct3D 11 / Metal / Vulkan). Borrow quota from your home desktop or a trusted teammate's expiring window with zero admin privileges and zero tokens written to your work machine — while keeping 100% of file edits and tool execution strictly local.

<br />

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Zero Token Sync · Residential Egress</strong><br />
      <sub>Credentials never leave the owner's machine. Every upstream request exits through native home broadband, avoiding datacenter or hopping-IP bans.</sub>
    </td>
    <td width="50%" valign="top">
      <strong>Serverless · Rootless Userspace Mesh</strong><br />
      <sub>Embedded <code>tsnet</code> WireGuard E2EE with Split-Proxy isolation: direct domestic P2P while isolating upstream AI proxies, with zero exposed LAN ports.</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <strong>Single-Process Dual-Shell · Zero WebView</strong><br />
      <sub>One binary hosts both <strong>Studio Workbench</strong> and <strong>Minimalist Tray</strong> in native GPU UI (Light / Dark / System). Switch with zero restarts; close to tray without dropping streams.</sub>
    </td>
    <td width="50%" valign="top">
      <strong>Granular Routing &amp; Lender Sovereignty</strong><br />
      <sub>Live mid-thread node hot-switching in Studio, per-provider routing in Tray, <code>Smart Burn</code> expiring-first scheduling, plus Reserve / Expiring-Only / Concurrency Cap / Kill Switch.</sub>
    </td>
  </tr>
</table>

## Dual-Shell Architecture

One process, one `AppService` kernel, two purpose-built native shells — switch seamlessly at any time with **zero restarts**.

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>EmberMesh Studio</h3>
      <p><sub>Multi-Agent Workbench · Default / <code>--studio</code></sub></p>
      <ul>
        <li><strong>Native Agent Harnesses</strong>: Built-in support for Claude Code, Codex, Antigravity, and custom ACP without touching global CLI configs</li>
        <li><strong>Shared Multi-Agent Sidebar</strong>: Unified projects &amp; threads across agents with <strong>Git Worktree isolation</strong> and unread completion indicators</li>
        <li><strong>Composer-Level Routing</strong>: Unified Node × Model × Quota selector with reasoning effort control and <strong>live mid-thread node hot-switching</strong></li>
        <li><strong>Integrated Workflow</strong>: Built-in Git Diff review, cross-platform PTY terminal (<code>go-pty</code> + <code>cvt</code>), and <code>Ctrl+K</code> / <code>⌘K</code> Command Palette</li>
      </ul>
    </td>
    <td width="50%" valign="top">
      <h3>Minimalist Tray Dashboard</h3>
      <p><sub>24/7 Home Lender &amp; External IDE Companion · <code>--dashboard</code> / <code>--silent</code></sub></p>
      <ul>
        <li><strong>Per-Provider Routing</strong>: Configure node selection, auto-failover, or Smart Burn independently for Codex, Claude, and Antigravity</li>
        <li><strong>Auto-Import &amp; Multi-Pool Quotas</strong>: Local credential auto-detection plus Antigravity split-pool (<code>gemini</code> / <code>claude_gpt</code>) telemetry</li>
        <li><strong>Ultra-Light Residency</strong>: Ideal for 24/7 home lending with Keep-Awake or staying inside your existing terminal / IDE</li>
        <li><strong>Zero-Pollution Attribution</strong>: Draggable Mini HUD (<code>292×72</code>), live color-coded tray dot, and native Claude Code <code>statusLine</code></li>
      </ul>
    </td>
  </tr>
</table>

## Why EmberMesh

| Dimension | Local Account Switchers / VPS Pools | EmberMesh |
| :--- | :--- | :--- |
| **Credentials** | Tokens copied to work laptops or remote VPS | **Zero Token Sync** — credentials never leave the owner's machine |
| **Egress IP** | Datacenter or hopping proxy IPs risk bans | **100% Native Residential IP** from the owner's broadband |
| **Networking** | Requires VPS + domain or admin TUN drivers | Userspace **`tsnet`** — zero server, rootless, zero LAN exposure |
| **Routing** | Single global upstream shared by all tasks | **Per-thread hot-switch in Studio + per-provider routing in Tray** |
| **Sovereignty** | Pools drain accounts without guardrails | **Locked / Reserve / Expiring-Only** + concurrency cap + **Kill Switch** |

## Architecture

```mermaid
flowchart LR
    STUDIO["EmberMesh Studio\n(Claude Code / Codex / Antigravity / ACP\nWorktree · Diff · PTY)"]
    AGENTS["External Coding Agents\n(Codex / Claude Code / Gemini CLI / Cursor)"]
    GW["Borrower Local Gateway\n127.0.0.1:17890\n/_s/{id} + Per-Provider + ≤32MB Failover"]
    WG["Tailscale WireGuard E2EE\n(Userspace tsnet · Rootless · Direct P2P)"]
    GUARD["Lender Sovereignty Guard\nWhoIs / HMAC-SHA256\nReserve / Expiring-Only / Cap / Kill Switch"]
    CPA["Embedded CLIProxyAPI/v8\n127.0.0.1:17892\nuTLS · Protocol Bridge · Quota Sniffer"]
    UP["OpenAI / Anthropic / Google"]

    STUDIO -->|"Per-Session SSE"| GW
    AGENTS -->|"Per-Provider SSE"| GW
    GW <==>|"E2EE Streaming Passthrough"| WG <==>|"Zero LAN Ports"| GUARD
    GUARD --> CPA -->|"Residential IP / Isolated Proxy"| UP
```

## Multi-Agent Ecosystem

Drive locally installed Agent CLIs directly inside **EmberMesh Studio** (per-session gateway isolation with zero edits to global config files), or wire up external clients with one click from Minimalist Tray (templates in [`integrations/`](./integrations/), full guide in [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)).

| Agent / Client | Studio Harness | External Endpoint | External Setup | Templates |
| :--- | :---: | :--- | :--- | :--- |
| **Claude Code** | Native · Hot-Switch | `/v1/messages` | Auto-merge + `statusLine` | [`integrations/claude-code`](./integrations/claude-code/) |
| **Codex Desktop & CLI** | Native · Hot-Switch | `/v1/responses` | Auto-write (WS disabled) | [`integrations/codex`](./integrations/codex/) |
| **Antigravity / Gemini CLI** | Native · Hot-Switch | `/v1beta/*` | Env snippet | [`integrations/gemini-cli`](./integrations/gemini-cli/) |
| **Custom ACP Agents** | Native | `/_s/{id}` | In-app setup | — |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | — | `/v1/chat/completions` | Custom Base URL | [`integrations/opencode-cursor-cline`](./integrations/opencode-cursor-cline/) |

<details>
<summary><strong>Zero-Context-Pollution Quota Attribution</strong></summary>

- **Studio Composer Capsule & Turn Footers**: Displays target node, 5-hour quota bar, and reset countdown inside the composer; renders actual egress node, latency, and failover path under each response without ever touching prompt context.
- **Floating Mini HUD (`292×72`)**: Draggable status pill in Minimalist Tray mode distinguishing Local, Own Remote, Partner, and Smart Burn across Light / Dark / System themes.
- **Terminal `statusLine` & Headers**: Read-only `GET /_embermesh/status` powers Claude Code's native `statusLine`; responses include `X-EmberMesh-Node` and `X-EmberMesh-Quota-Source` alongside a color-coded tray icon.

</details>

## Quick Start

1. **Home Desktop (Lender)**
   - Launch EmberMesh (`embermesh --dashboard` or `--silent` for 24/7 lending) and sign in to Tailscale (rootless, no admin required).
   - Sign in to your Codex / Claude / Antigravity accounts or use **local credential auto-import**. If upstream AI APIs require a proxy, set **Upstream AI Proxy** in Settings (domestic `tsnet` P2P remains direct).
   - Set lending sovereignty to **Reserve (15%)** or **Expiring-Only**, and enable Keep-Awake.
2. **Work Laptop / Partner Machine (Borrower)**
   - Run the single-binary EmberMesh (**no AI sign-in required**, zero tokens written to disk). Devices on the same Tailscale account trust each other automatically; cross-account partners share a **Pairing Secret (HMAC-SHA256)**.
   - **In Studio**: Add a local Git repository, start a thread, pick a node or **Smart Burn** in the composer selector, and hot-switch mid-conversation anytime.
   - **In Minimalist Tray**: Configure Manual / Auto Failover / Smart Burn independently per provider (Codex, Claude, Antigravity) and click **Configure Agent**.

> [!TIP]
> **CLI Launch Flags**: `--studio` (open Studio Workbench), `--dashboard` / `--tray` (open Minimalist Tray), `--silent` / `--minimized` (start minimized to tray).

## Build from Source

Requires **Go `1.27.4+`** (see [`go.mod`](./go.mod)). Windows and Linux compile as pure Go (`CGO_ENABLED=0`, no Node.js, C compiler, or WebView); macOS requires Xcode Command Line Tools (`CGO_ENABLED=1`, macOS `12.0+`).

```bash
task build          # Build unified single binary for current OS (bin/embermesh[.exe])
task run            # Build and launch EmberMesh (defaults to Studio Workbench)
task run:dashboard  # Build and launch directly in Minimalist Tray (--dashboard)
task package:darwin # Package bin/EmberMesh.app bundle on macOS
task test           # Run full unit, integration, and headless Viva UI tests
task lint           # Run golangci-lint v2 and cross-OS go vet checks
```

<details>
<summary><strong>Manual Cross-Platform Build &amp; Test Commands (with Mandatory Pruning Tags)</strong></summary>

All builds and tests must include the Tailscale pruning tags to physically disable `logtail` telemetry and trim binary size:

```bash
TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"

# Run full test suite (including headless Viva UI tests)
go test -v -tags "$TS_TAGS" ./internal/... ./build/windows/patchres/...

# Windows (CGO_ENABLED=0 + PE icon & version resource injection)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh.exe ./cmd/embermesh
go run ./build/windows/patchres bin/embermesh.exe build/windows/icon.ico

# Linux (CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh

# macOS (CGO_ENABLED=1)
CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=12.0 CGO_CFLAGS="-mmacosx-version-min=12.0" CGO_LDFLAGS="-mmacosx-version-min=12.0" \
  go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh
```

</details>

## Security & Privacy

> [!IMPORTANT]
> - **Zero Exposed LAN Ports**: Local gateway binds strictly to `127.0.0.1`; P2P listeners live exclusively inside `tsnet`'s userspace memory stack.
> - **Zero-Payload Logging**: Prompts, code snippets, diffs, and model outputs are never logged or transmitted to any telemetry service.
> - **Global Config Isolation**: Unless you explicitly trigger the tray's one-click write action, Studio never modifies `~/.codex/`, `~/.claude/`, or `~/.gemini/` global configs.
> - **Zero Telemetry**: Builds enforce `ts_omit_logtail` at compile time with `Logf: logger.Discard`.

## Documentation

*(Detailed architecture and PRD documents are currently written in Chinese.)*

| Topic | Documents |
| :--- | :--- |
| **Core Mesh** | [Product Requirements (PRD)](./docs/PRD.md) · [Technical Spec](./docs/TECH_SPEC.md) |
| **EmberMesh Studio** | [Workbench PRD](./docs/PRD_WORKBENCH.md) · [Workbench Tech Spec](./docs/TECH_SPEC_WORKBENCH.md) |
| **Viva Native UI** | [Migration PRD](./docs/PRD_VIVA_MIGRATION.md) · [Engineering Plan](./docs/PLAN_VIVA_MIGRATION.md) |
| **Integrations & Contributing** | [Multi-Agent Guide](./docs/AGENTS_GUIDE.md) · [AGENTS.md](./AGENTS.md) |

## Acknowledgments & License

EmberMesh builds on outstanding open-source projects — full notices and licenses are listed in [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md):

- [**CLIProxyAPI**](https://github.com/router-for-me/CLIProxyAPI) (MIT) — Embedded multi-protocol bridge, isolated OAuth, uTLS, and rate-limit quota sniffing
- [**Tailscale `tsnet`**](https://github.com/tailscale/tailscale) (BSD-3-Clause) — Serverless, rootless userspace WireGuard mesh (powered by [wireguard-go](https://github.com/WireGuard/wireguard-go) & [gVisor](https://github.com/google/gvisor))
- [**Viva**](https://github.com/vivaui/viva) (Apache-2.0) — Zero-WebView, event-driven Go native GPU desktop & system tray framework
- [**go-pty**](https://github.com/aymanbagabas/go-pty) (MIT) & [**Charm VT (`cvt`)**](https://charm.land/cvt) (MIT) — Cross-platform integrated PTY and terminal emulation in Studio
- [**Chroma**](https://github.com/alecthomas/chroma) (MIT) & [**Inter**](https://github.com/rsms/inter) (SIL OFL-1.1) — Pure Go syntax highlighting and UI typography

---

<div align="center">
  <sub>Released under the <a href="./LICENSE">MIT License</a> · Third-party notices in <a href="./THIRD_PARTY_NOTICES.md">THIRD_PARTY_NOTICES.md</a></sub>
</div>
