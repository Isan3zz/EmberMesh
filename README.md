<div align="center">

<img src="./build/linux/icons/256x256.png" width="88" height="88" alt="EmberMesh Logo" />

<h1>EmberMesh</h1>

<p>
  <strong>跨设备 / 熟人搭子 AI 订阅算力 P2P 网格 &amp; 纯 Go 原生多 Agent 工作台</strong><br />
  <sub>零公网服务器 · 免管理员权限 · 凭证不出本机 · 原生住宅 IP · 零 WebView GPU 原生桌面</sub>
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
  <strong>中文</strong> &nbsp;·&nbsp; <a href="./README_EN.md">English</a>
</p>

<p>
  <a href="#一核双壳">一核双壳</a> &nbsp;·&nbsp;
  <a href="#为什么选择-embermesh">设计取舍</a> &nbsp;·&nbsp;
  <a href="#系统架构">系统架构</a> &nbsp;·&nbsp;
  <a href="#多-agent-生态">多 Agent 生态</a> &nbsp;·&nbsp;
  <a href="#快速上手">快速上手</a> &nbsp;·&nbsp;
  <a href="#从源码构建">源码构建</a>
</p>

</div>

---

EmberMesh 将 [`CLIProxyAPI/v8`](https://github.com/router-for-me/CLIProxyAPI) 多协议引擎与 [`tailscale.com/tsnet`](https://github.com/tailscale/tailscale) 用户态加密网格内嵌为单进程二进制，基于 [`Viva`](https://github.com/vivaui/viva) 原生 GPU 渲染（Direct3D 11 / Metal / Vulkan）打造。办公电脑无需管理员权限、无需个人 Token 落盘，即可借用家里主力机或熟人搭子临期额度的原生住宅出口进行推理，同时所有代码与工具执行 100% 留在本地。

<br />

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>凭证不出本机 · 住宅 IP 防封</strong><br />
      <sub>Zero Token Sync：敏感凭证永远只留在号主本机，推理请求始终从号主原生家庭宽带发出，杜绝机场/机房 IP 跳变风控。</sub>
    </td>
    <td width="50%" valign="top">
      <strong>零服务器 · 免提权用户态组网</strong><br />
      <sub>内嵌 <code>tsnet</code> WireGuard 端到端加密与 Split-Proxy 双通道隔离：国内设备 P2P 直连，仅 AI 上游走独立代理，物理网卡零端口暴露。</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <strong>单进程「一核双壳」· 零 WebView</strong><br />
      <sub>单二进制承载 <strong>Studio 工作台</strong>与<strong>极简托盘</strong>两套原生 GPU 界面（浅/深/跟随系统），顶栏一键零重启切换，关窗自动收起不断流。</sub>
    </td>
    <td width="50%" valign="top">
      <strong>精细化调度与出借主权</strong><br />
      <sub>支持 Studio 会话级不重启热切算力、托盘分渠道独立路由、<code>Smart Burn</code> 临期优先，以及锁定 / 留底 / 仅临期 / 并发锁 / 一键掐断。</sub>
    </td>
  </tr>
</table>

## 一核双壳

同一个进程、同一个 `AppService` 内核，按场景提供两套原生桌面形态，点击顶栏或托盘菜单随时**零重启切换**。

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>EmberMesh Studio</h3>
      <p><sub>多 Agent 算力工作台 · 默认入口 / <code>--studio</code></sub></p>
      <ul>
        <li><strong>原生驱动多 Agent</strong>：支持 Claude Code、Codex、Antigravity 与自定义 ACP，绝不篡改全局 CLI 配置</li>
        <li><strong>跨 Agent 共享工作区</strong>：左侧共享项目与会话栏，支持 <strong>Git Worktree 并发隔离</strong>与未读完成提示</li>
        <li><strong>输入框级算力调度</strong>：统一「节点 × 模型 × 额度」选择器，按线程选节点与推理深度，<strong>对话中途不重启热切算力</strong></li>
        <li><strong>一站式代码闭环</strong>：内置 Git Diff 审查、跨平台 PTY 终端（<code>go-pty</code> + <code>cvt</code>）与 <code>Ctrl+K</code> / <code>⌘K</code> 命令面板</li>
      </ul>
    </td>
    <td width="50%" valign="top">
      <h3>极简托盘仪表盘</h3>
      <p><sub>纯出借常驻 &amp; 外部工具搭档 · <code>--dashboard</code> / <code>--silent</code></sub></p>
      <ul>
        <li><strong>按渠道独立路由</strong>：Codex、Claude、Antigravity 各自独立指定目标节点、故障转移或临期优先策略</li>
        <li><strong>多池与凭证自动导入</strong>：自动检测导入本机凭证，完整展示 Antigravity 分池（<code>gemini</code> / <code>claude_gpt</code>）配额</li>
        <li><strong>轻量化后台常驻</strong>：家里主力机 7×24 纯出借或继续留在原版 IDE / 终端中使用，支持防系统休眠</li>
        <li><strong>零污染归属指示</strong>：支持可拖动迷你悬浮胶囊（<code>292×72</code>）、托盘状态色点与 Claude Code <code>statusLine</code></li>
      </ul>
    </td>
  </tr>
</table>

## 为什么选择 EmberMesh

| 维度 | 传统单机多号壳 / 公网 VPS 号池 | EmberMesh |
| :--- | :--- | :--- |
| **凭证位置** | Token 需拷贝至办公电脑或公网服务器 | **凭证绝不出本机**，借用端零敏感文件落盘 |
| **出口指纹** | 机房 IP 或异地代理跳变易触发封号 | **100% 原生住宅宽带出口**，始终由号主本机发出 |
| **组网门槛** | 需维护 VPS + 域名，或管理员权限安装 TUN | 用户态 **`tsnet`**，零公网服务器、免提权、零监听暴露 |
| **路由粒度** | 整机单一出口，不同工具/任务互相抢占 | **Studio 会话级热切 + 托盘分渠道独立路由** + 临期优先 |
| **主权保护** | 号池无差别榨干，影响号主自用 | **锁定 / 留底 / 仅临期** + 并发上限 + **一键掐断** |

## 系统架构

```mermaid
flowchart LR
    STUDIO["EmberMesh Studio\n(Claude Code / Codex / Antigravity / ACP\nWorktree · Diff · PTY)"]
    AGENTS["外部编程 Agent\n(Codex / Claude Code / Gemini CLI / Cursor)"]
    GW["借用端本地网关\n127.0.0.1:17890\n/_s/{id} + 分渠道路由 + ≤32MB 故障转移"]
    WG["Tailscale WireGuard E2EE\n(用户态 tsnet · 免提权 · 国内直连)"]
    GUARD["出借端主权守卫\nWhoIs / HMAC-SHA256\n留底 / 仅临期 / 并发锁 / 一键掐断"]
    CPA["内嵌 CLIProxyAPI/v8\n127.0.0.1:17892\nuTLS · 协议互转 · 额度嗅探"]
    UP["OpenAI / Anthropic / Google"]

    STUDIO -->|"会话级 SSE"| GW
    AGENTS -->|"分渠道 SSE"| GW
    GW <==>|"端到端加密流式透传"| WG <==>|"零物理端口监听"| GUARD
    GUARD --> CPA -->|"原生住宅宽带 / 独立出海代理"| UP
```

## 多 Agent 生态

直接在 **EmberMesh Studio** 中原生驱动本地 Agent CLI（自动会话隔离、不改动全局配置），或在极简托盘点击 **配Agent** 一键接入外部客户端（配置模板见 [`integrations/`](./integrations/)，完整说明见 [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)）。

| Agent / 客户端 | Studio 原生驱动 | 外部协议入口 | 外部配置方式 | 模板目录 |
| :--- | :---: | :--- | :--- | :--- |
| **Claude Code** | 原生 · 会话热切 | `/v1/messages` | 一键自动合并 + `statusLine` | [`integrations/claude-code`](./integrations/claude-code/) |
| **Codex Desktop & CLI** | 原生 · 会话热切 | `/v1/responses` | 一键自动写入（自动禁 WS） | [`integrations/codex`](./integrations/codex/) |
| **Antigravity / Gemini CLI** | 原生 · 会话热切 | `/v1beta/*` | 环境变量复制 | [`integrations/gemini-cli`](./integrations/gemini-cli/) |
| **自定义 ACP Agent** | 原生接入 | `/_s/{id}` | Studio 内配置 | — |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | — | `/v1/chat/completions` | 通用 Base URL | [`integrations/opencode-cursor-cline`](./integrations/opencode-cursor-cline/) |

<details>
<summary><strong>零上下文污染的实时额度归属机制</strong></summary>

- **Studio 算力胶囊与回合脚标**：输入框底部实时显示目标节点、5h 进度条与倒计时；每轮回复底部以弱对比度元数据展示真实出站节点、耗时与跨机故障转移轨迹，绝不注入 Prompt 上下文。
- **迷你悬浮胶囊（`292×72`）**：托盘模式下可拖动至 IDE/终端任意角落，以四色语义区分本机、自有远端、搭子机与临期优先，跟随浅色 / 深色 / 系统外观。
- **终端状态栏与诊断头**：只读接口 `GET /_embermesh/status` 驱动 Claude Code 底部原生 `statusLine`；网关响应附带 `X-EmberMesh-Node` 与 `X-EmberMesh-Quota-Source`，配合系统托盘实时色点。

</details>

## 快速上手

1. **家里主力机（出借端）**
   - 运行 EmberMesh（纯出借推荐 `embermesh --dashboard` 或 `--silent`），登录 Tailscale 组网（免管理员权限）。
   - 登录你的 Codex / Claude / Antigravity 订阅，或使用**本机凭证自动检测导入**；如需代理出海，在设置中填写 **AI 上游出站代理**（不影响国内 `tsnet` 直连）。
   - 将出借主权设为 **常规（留 15%）** 或 **仅临期**，开启防系统休眠。
2. **办公电脑 / 搭子电脑（借用端）**
   - 运行单文件 EmberMesh（**无需登录任何 AI 账号**，零敏感凭证落盘）。同 Tailscale 账号自动互信；跨账号搭子可在设置中填入双方约定的 **Pairing Secret（HMAC-SHA256）**。
   - **Studio 模式**：导入本地项目、新建对话，在输入框底部的统一选择器中按线程选定节点或 **Smart Burn**，随时不重启热切算力。
   - **极简托盘模式**：按渠道（Codex / Claude / Antigravity）独立选择手动指定、自动转移或临期优先，点击 **配Agent** 即可接入外部工具。

> [!TIP]
> **常用启动参数**：`--studio`（默认进入工作台）、`--dashboard` / `--tray`（进入极简托盘）、`--silent` / `--minimized`（静默启动到系统托盘）。

## 从源码构建

需要 **Go `1.27.4+`**（见 [`go.mod`](./go.mod)）。Windows / Linux 为纯 Go `CGO_ENABLED=0` 构建（无需 Node.js、C 编译器或 WebView）；macOS 需 Xcode Command Line Tools（`CGO_ENABLED=1`，最低 macOS `12.0`）。

```bash
task build          # 构建当前平台统一单二进制（bin/embermesh[.exe]）
task run            # 构建并启动 EmberMesh（默认 Studio 工作台）
task run:dashboard  # 构建并以极简托盘仪表盘启动（--dashboard）
task package:darwin # 在 macOS 上打包 bin/EmberMesh.app
task test           # 运行全量单元测试与无头 Viva UI 测试
task lint           # 运行 golangci-lint v2 与跨平台 go vet 检查
```

<details>
<summary><strong>手动跨平台构建与测试命令（含强制 Tailscale 裁剪 Tags）</strong></summary>

编译与测试必须携带以下裁剪标签，以物理禁用 `logtail` 上报并大幅缩减体积：

```bash
TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"

# 全量测试（含无头 Viva UI 测试）
go test -v -tags "$TS_TAGS" ./internal/... ./build/windows/patchres/...

# Windows (CGO_ENABLED=0 + 写入图标与版本资源)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh.exe ./cmd/embermesh
go run ./build/windows/patchres bin/embermesh.exe build/windows/icon.ico

# Linux (CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh

# macOS (CGO_ENABLED=1)
CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=12.0 CGO_CFLAGS="-mmacosx-version-min=12.0" CGO_LDFLAGS="-mmacosx-version-min=12.0" \
  go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh
```

</details>

## 安全与隐私

> [!IMPORTANT]
> - **物理网卡零暴露**：本地网关严格绑定 `127.0.0.1`；跨机接口仅存在于 `tsnet` 用户态虚拟网卡内存中。
> - **零正文日志（Zero-Payload Logging）**：严禁记录或上报 Prompt、代码片段、Diff 或模型回复正文。
> - **全局配置隔离**：除托盘主动触发“写入配置”外，Studio 绝不改动 `~/.codex/`、`~/.claude/`、`~/.gemini/` 全局配置。
> - **零遥测外传**：编译期强制启用 `ts_omit_logtail` 且将内部日志器设为 `logger.Discard`。

## 文档索引

| 主题 | 文档 |
| :--- | :--- |
| **核心网格** | [产品需求 PRD](./docs/PRD.md) · [技术规格 TECH_SPEC](./docs/TECH_SPEC.md) |
| **EmberMesh Studio** | [工作台 PRD](./docs/PRD_WORKBENCH.md) · [工作台技术规格](./docs/TECH_SPEC_WORKBENCH.md) |
| **Viva 原生 UI 迁移** | [迁移 PRD](./docs/PRD_VIVA_MIGRATION.md) · [工程计划](./docs/PLAN_VIVA_MIGRATION.md) |
| **接入与开发** | [多 Agent 接入指南](./docs/AGENTS_GUIDE.md) · [AI 助手与开发约定](./AGENTS.md) |

## 致谢与许可

EmberMesh 站在以下优秀开源项目的肩膀上构建，完整第三方依赖与许可全文见 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)：

- [**CLIProxyAPI**](https://github.com/router-for-me/CLIProxyAPI)（MIT）— 同进程内嵌多协议互转、OAuth 托管、uTLS 与限额响应头嗅探
- [**Tailscale `tsnet`**](https://github.com/tailscale/tailscale)（BSD-3-Clause）— 零服务器、免提权用户态 P2P WireGuard 组网（基于 [wireguard-go](https://github.com/WireGuard/wireguard-go) 与 [gVisor](https://github.com/google/gvisor)）
- [**Viva**](https://github.com/vivaui/viva)（Apache-2.0）— 零 WebView、事件驱动的 Go 原生 GPU 桌面与托盘框架
- [**go-pty**](https://github.com/aymanbagabas/go-pty)（MIT）& [**Charm VT (`cvt`)**](https://charm.land/cvt)（MIT）— Studio 跨平台内置 PTY 与终端仿真
- [**Chroma**](https://github.com/alecthomas/chroma)（MIT）& [**Inter**](https://github.com/rsms/inter)（SIL OFL-1.1）— 纯 Go 代码语法高亮与界面字体

---

<div align="center">
  <sub>Released under the <a href="./LICENSE">MIT License</a> · Third-party notices in <a href="./THIRD_PARTY_NOTICES.md">THIRD_PARTY_NOTICES.md</a></sub>
</div>
