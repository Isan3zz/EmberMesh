# 🔥 EmberMesh

**中文** | [English](./README_EN.md)

**零公网服务器 · 免管理员权限 · 凭证不出本机 · 原生住宅 IP 防封号的跨设备 / 熟人搭子 AI 订阅算力 P2P 网格与多 Agent 工作台**

[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go)](https://go.dev/)
[![Viva UI](https://img.shields.io/badge/UI-Viva%20GPU%20Native-f97316)](https://vivaui.dev/)
[![Tailscale tsnet](https://img.shields.io/badge/Mesh-tsnet%20WireGuard-4B5563)](https://tailscale.com/)
[![License: MIT](https://img.shields.io/badge/License-MIT-22c55e.svg)](./LICENSE)

EmberMesh 将成熟的 AI 多协议引擎（同进程免 Fork 内嵌 [`CLIProxyAPI/v8`](https://github.com/router-for-me/CLIProxyAPI) SDK）与免提权用户态 P2P 加密网格（[`tailscale.com/tsnet`](https://github.com/tailscale/tailscale)）合为一体，基于 [`Viva`](https://github.com/vivaui/viva)（Go 原生 GPU 加速桌面框架：Windows Direct3D 11 / macOS Metal / Linux Vulkan）构建为**零浏览器/WebView 运行时依赖、单进程单二进制「一核双壳」原生桌面应用**（支持浅色 / 深色 / 跟随系统三态主题）：

- **EmberMesh Studio（多 Agent 算力工作台）**：在一个轻量级原生工作台内并行驱动 Claude Code、Codex、Antigravity 及自定义 ACP Agent，支持 Git Worktree 并发隔离、会话级独立选节点与不重启热切算力、Diff 审阅与内置终端。
- **极简托盘仪表盘（Minimalist Tray）**：适合家里主力机 7×24 纯出借或继续使用外部 IDE/CLI，支持分渠道独立路由、迷你置顶浮窗与一键零重启切换。

让你的办公电脑在**零管理员权限、零个人 Token 落盘**的前提下，通过端到端加密隧道借用家里主力机（或熟人搭子临期闲置额度）的原生住宅宽带出口进行无状态推理；所有代码读写与工具执行仍 100% 留在本地。

---

## 为什么做 EmberMesh？

| 对比维度 | 传统单机多号壳 / 公网 VPS 号池 | 🔥 EmberMesh（P2P 算力网格 + 多 Agent 工作台） |
| :--- | :--- | :--- |
| **凭证物理位置** | 必须把 Token 拷贝到公司电脑或公网服务器 | **凭证绝对不出本机（Zero Token Sync）**，办公机零敏感文件落盘 |
| **出站网络指纹** | 异地机场 IP / 机房 IP 跳变极易触发高价订阅封号 | **100% 原生住宅出口**，请求永远从号主家里固定宽带发出 |
| **组网与权限门槛** | 需买公网 VPS + 域名，或需管理员装 TUN 虚拟网卡 | 内嵌用户态 **`tsnet`**，**零公网服务器、免管理员权限、物理网卡零端口暴露** |
| **国内直连与出海分流** | 开系统梯子导致国内两台机互相绕路海外 | **双通道代理物理隔离（Split-Proxy）**：国内设备直连 P2P，仅 AI 出海走本地代理 |
| **精细化算力调度** | 整机全局单一出口，不同工具/任务互相抢占 | **托盘按渠道独立路由 + Studio 按会话独立选节点/热切**，支持 `🔥 Smart Burn` 临期优先 |
| **出借主权保护** | 号池无差别榨干，无法保护号主自用 | **三档出借主权**：`锁定` / `常规留底 (如15%)` / `仅借临期余量` + 并发上限 + **一键掐断** |

---

## 单进程「一核双壳」形态

EmberMesh 编译为**单个可执行文件、单个运行进程**，在同一个 `AppService` 算力内核上同时承载两套原生界面，点击顶栏或托盘菜单即可**一键零重启切换**；关闭 Studio 窗口会自动收起到系统托盘，外部借用流不断线。

| 形态 | 适用场景 | 核心能力 |
| :--- | :--- | :--- |
| **EmberMesh Studio**<br>（多 Agent 工作台，默认入口 / `--studio`） | 多开任务并行写代码、希望按会话分流借用额度并一站式审阅改动 | • 原生驱动 **Claude Code / Codex / Antigravity / 自定义 ACP**<br>• 侧边栏跨 Agent 共享项目与会话，左侧边条区分 Agent，支持未读完成微光提示<br>• **Git Worktree 并发隔离**与直达式新对话页（可选基线分支 / 直接工作区）<br>• 输入框级**「统一节点 × 模型 × 额度选择器」**：按会话独立选节点与推理深度，**对话中途不重启热切算力**，附带零污染回合归属脚标<br>• 内置 **Git Diff 审阅面板**、**跨平台 PTY 终端**（`go-pty` + `cvt`）与 **`Ctrl+K` / `⌘K` 命令面板** |
| **极简托盘仪表盘**<br>（`--dashboard` / `--tray` / `--silent`） | 家里主力机 7×24 纯出借，或留在原版 Codex / Claude Code / Cursor / 终端中工作 | • **按渠道独立路由**：Codex / Claude / Antigravity 各自独立指定节点或策略<br>• **本机凭证自动检测导入** & **Antigravity 多池配额**（`gemini` / `claude_gpt`）展示<br>• 四层实时额度归属可视化（迷你悬浮胶囊 / 主面板流水 / 终端 `statusLine` / 托盘色点） |

---

## 系统架构

```mermaid
flowchart LR
    STUDIO["EmberMesh Studio 工作台\n(Claude Code / Codex / Antigravity / ACP\nGit Worktree · Diff · PTY 终端)"]
    AGENTS["外部编程 Agent\n(Codex / Claude Code / Gemini CLI / Cursor / OpenCode)"]
    GW["借用端 EmberMesh 本地网关\n127.0.0.1:17890\n会话级 /_s/{id} + 分渠道路由 + ≤32MB 有界故障转移"]
    WG["Tailscale WireGuard E2EE\n(用户态 tsnet · 免提权 · 国内直连)"]
    GUARD["出借端主权守卫\nWhoIs / 搭子 HMAC-SHA256\n+ 留底 / 仅临期 / 并发锁 / 一键掐断"]
    CPA["内嵌 CLIProxyAPI/v8 SDK\n127.0.0.1:17892\n(uTLS 指纹 + 协议互转 + 被动额度嗅探)"]
    UP["OpenAI / Anthropic / Google 官方上游"]

    STUDIO -->|"会话级 HTTP SSE"| GW
    AGENTS -->|"分渠道 HTTP SSE"| GW
    GW <==>|"端到端加密流式透传"| WG <==>|"零物理端口监听"| GUARD
    GUARD --> CPA -->|"原生家庭宽带 / 独立出海代理"| UP
```

---

## 多 Agent 支持矩阵（Studio 原生驱动 + 外部按需即插即用）

你可以直接在 **EmberMesh Studio** 中原生驱动本地已安装的 Agent CLI（自动隔离会话路由且**不改动全局配置文件**），也可以在极简托盘中点击 **`配Agent`** 一键写入，或取用 [`integrations/`](./integrations/) 下的配置模板（详见 [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)）：

| Agent / 客户端 | Studio 原生驱动 | 外部协议入口 | 外部一键配置 | 实时查看“本机 vs 远端额度” | 配置模板 |
| :--- | :---: | :--- | :---: | :--- | :--- |
| **Claude Code** | ✅ 会话级热切 | `/v1/messages` | ✅ 自动合并 | Studio 回合脚标 / 终端 `statusLine` / 迷你浮窗 | [`integrations/claude-code`](./integrations/claude-code/) |
| **Codex 桌面端 & CLI** | ✅ 会话级热切 | `/v1/responses`（自动禁 WS） | ✅ 自动写入 | Studio 回合脚标 / `◱` 迷你浮窗 + 主面板流水 | [`integrations/codex`](./integrations/codex/) |
| **Antigravity / Gemini CLI** | ✅ 会话级热切 | `/v1beta/*` | 环境变量复制 | Studio 回合脚标 / 多池余量卡片 / 迷你浮窗 | [`integrations/gemini-cli`](./integrations/gemini-cli/) |
| **自定义 ACP Agent** | ✅ 原生接入 | 按会话 `/_s/<id>` | Studio 内配置 | Studio 回合脚标 + 顶栏 Mesh 状态胶囊 | — |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | — | `/v1/chat/completions` | 通用 Base URL | `◱` 迷你置顶浮窗 + 托盘色点 | [`integrations/opencode-cursor-cline`](./integrations/opencode-cursor-cline/) |

### 零上下文污染的实时“额度归属”可视化
- **Studio 输入框算力胶囊 & 回合归属脚标**：输入框底部实时显示目标节点、5h 进度条与倒计时；每条回复底部以弱对比度元数据展示真实出站节点、耗时与故障转移轨迹，绝不注入 Prompt 上下文。
- **迷你置顶悬浮胶囊（`◱`，`292×72`）**：极简托盘下可任意拖动至 IDE/终端角落，🟢 **绿 = 本机**、🔵 **蓝 = 自有远端机**、🟣 **紫 = 搭子机**，支持浅色 / 深色 / 跟随系统三态外观。
- **主面板实时归属横幅 + 终端原生状态栏**：内置只读 `GET /_embermesh/status` 支持 Claude Code `statusLine`；网关响应附带 `X-EmberMesh-Node` 与 `X-EmberMesh-Quota-Source`，托盘图标色点随路由与被借用状态动态变化。

---

## 快速上手

1. **家里主力机（出借端）**：
   - 运行 EmberMesh（纯出借推荐以 `embermesh --dashboard` 或 `--silent` 托盘常驻）-> 登录 Tailscale 组网（免管理员权限）；
   - 点击 `🔑` 登录你的 Codex / Claude / Antigravity 订阅，或使用**本机凭证自动检测导入**；
   - 如需本地代理出海，点击 `⚙️` 填写 **AI 上游出站代理**（如 `socks5://127.0.0.1:7890`，不影响国内 `tsnet` 直连）；
   - 切换出借主权为 **`常规 (留15%)`** 或 **`⏳ 仅临期`**，开启 `☕` 防系统休眠。
2. **办公电脑 / 搭子电脑（借用端）**：
   - 运行单文件 EmberMesh（**无需登录任何 AI 账号**，零敏感凭证落盘）；
   - 同 Tailscale 账号自动免密互信；跨账号搭子互借可在 `⚙️` 填入双方约定的 **Pairing Secret（HMAC-SHA256）**；
   - **在 Studio 工作台中使用**：导入本地项目、新建对话，直接在输入框底部的「节点 × 模型 × 额度选择器」中为当前线程选定节点或 **`🔥 临期优先（Smart Burn）`**，随时可无重启热切算力；
   - **配合外部工具使用**：切换至极简托盘，按渠道（Codex / Claude / Antigravity）独立选择 **`手动指定`** / **`自动转移`** / **`🔥 临期优先`**，点击 **`配Agent`** 接入即可。

> **常用启动参数**：`--studio`（直接进入工作台）、`--dashboard` 或 `--tray`（直接进入极简托盘）、`--silent` 或 `--minimized`（静默启动到系统托盘）。

---

## 从源码构建

### 环境要求
- Go `1.27.4+`（见 [`go.mod`](./go.mod)）
- **Windows / Linux**：纯 Go `CGO_ENABLED=0` 直接编译，**无需安装 Node.js、无需 C 编译器、无需 WebView2 / WebKitGTK**
- **macOS**：需安装 Xcode Command Line Tools（`CGO_ENABLED=1` 对接 Cocoa & Metal，最低系统版本 `12.0`）

### 强制裁剪编译 Tags（物理禁用 Tailscale `logtail` 上报并大幅缩减体积）

```bash
TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"
```

### 使用 Taskfile（推荐）

```bash
task build          # 构建当前平台统一单二进制（bin/embermesh[.exe]）
task run            # 构建并直接启动 EmberMesh（默认 Studio 工作台）
task run:dashboard  # 构建并以极简托盘仪表盘启动（--dashboard）
task package:darwin # 在 macOS 上打包 bin/EmberMesh.app
task test           # 运行全部 Go 单元测试与无头 Viva UI 测试
task lint           # 运行 golangci-lint v2 与跨平台 go vet 检查
```

### 手动测试、检查与构建

```bash
# 运行全部单元测试（含无头 Viva UI 测试）
go test -v -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./internal/... ./build/windows/patchres/...

# 1. Windows (CGO_ENABLED=0，纯 Go 编译并写入图标与版本资源，零 WebView2 依赖)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh.exe ./cmd/embermesh
go run ./build/windows/patchres bin/embermesh.exe build/windows/icon.ico

# 2. Linux (CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh

# 3. macOS (CGO_ENABLED=1)
CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=12.0 CGO_CFLAGS="-mmacosx-version-min=12.0" CGO_LDFLAGS="-mmacosx-version-min=12.0" \
  go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s" -o bin/embermesh ./cmd/embermesh
```

---

## 安全与隐私承诺

- **物理网卡零暴露**：本地网关严格绑定 `127.0.0.1`；跨机接口仅存在于 `tsnet` 用户态虚拟网卡内存中。
- **零正文日志原则（Zero-Payload Logging）**：任何日志与统计均严禁记录 Prompt、代码片段、Diff 或模型回复正文。
- **不改用户全局配置**：除用户在托盘主动触发“写入配置”外，Studio 绝不修改 `~/.codex/`、`~/.claude/`、`~/.gemini/` 全局配置。
- **无 Tailscale 日志外传**：编译期强制启用 `ts_omit_logtail` 且设置 `Logf: logger.Discard`。

## 文档索引

- 产品需求文档（核心网格 & Studio 工作台）：[docs/PRD.md](./docs/PRD.md) · [docs/PRD_WORKBENCH.md](./docs/PRD_WORKBENCH.md)
- 技术规格与避坑手册（核心网格 & Studio 工作台）：[docs/TECH_SPEC.md](./docs/TECH_SPEC.md) · [docs/TECH_SPEC_WORKBENCH.md](./docs/TECH_SPEC_WORKBENCH.md)
- Viva 原生 UI 迁移需求与工程计划：[docs/PRD_VIVA_MIGRATION.md](./docs/PRD_VIVA_MIGRATION.md) · [docs/PLAN_VIVA_MIGRATION.md](./docs/PLAN_VIVA_MIGRATION.md)
- 多 Agent 接入与实时额度归属指南：[docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)
- 贡献与 AI 助手开发约定：[AGENTS.md](./AGENTS.md)

## 致谢（Acknowledgments）

EmberMesh 站在以下优秀开源项目的肩膀上构建，特此向相关作者与社区致谢：

- **[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)**（MIT）：提供同进程内嵌的多协议互转、隔离式多渠道 OAuth 托管、uTLS 指纹握手与实时限额响应头信号提取能力。
- **[Tailscale (`tsnet`)](https://github.com/tailscale/tailscale)**（BSD-3-Clause）：提供零公网服务器、免管理员权限的用户态 P2P 加密组网能力（底层网络栈基于 [wireguard-go](https://github.com/WireGuard/wireguard-go) 与 [gVisor](https://github.com/google/gvisor)）。
- **[Viva](https://github.com/vivaui/viva)**（Apache-2.0）：提供零浏览器/WebView 依赖、事件驱动零闲置开销的 Go 原生 GPU 加速桌面窗口与系统托盘框架。
- **[go-pty](https://github.com/aymanbagabas/go-pty)**（MIT）& **[Charm VT (`cvt`)](https://charm.land/cvt)**（MIT）：为 Studio 提供跨平台内置 PTY 进程与终端仿真能力。
- **[Chroma](https://github.com/alecthomas/chroma)**（MIT）：为 Studio 代码块与 Diff 视图提供纯 Go 语法高亮。
- **[Inter](https://github.com/rsms/inter)**（SIL OFL-1.1）：提供高精度界面英数排版字体。

完整的第三方依赖仓库清单与许可证全文详见 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。

## License

本项目采用 [MIT](./LICENSE) 许可证发布；第三方开源组件版权与许可声明见 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。
