# 🔥 EmberMesh

**零公网服务器 · 免管理员权限 · 凭证不出本机 · 原生住宅 IP 防封号的跨设备 / 熟人搭子 AI 订阅算力 P2P 协同借用客户端**

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go)](https://go.dev/)
[![Wails v3](https://img.shields.io/badge/Wails-v3.2-df0000)](https://v3.wails.io/)
[![Tailscale tsnet](https://img.shields.io/badge/Mesh-tsnet%20WireGuard-4B5563)](https://tailscale.com/)
[![License: MIT](https://img.shields.io/badge/License-MIT-22c55e.svg)](./LICENSE)

EmberMesh 把成熟的 AI 多协议引擎（同进程免 Fork 内嵌 [`CLIProxyAPI/v8`](https://github.com/router-for-me/CLIProxyAPI) SDK）装进免提权的用户态 P2P 加密网格（[`tailscale.com/tsnet`](https://github.com/tailscale/tailscale)）中，基于 [`Wails v3`](https://github.com/wailsapp/wails) 封装为**单进程、单二进制原生桌面托盘客户端**（Windows / macOS / Linux）。

让你的办公电脑在**零管理员权限、零个人 Token 落盘**的前提下，直接通过端到端加密隧道借用家里主力机（或熟人开发搭子即将过期的临期闲置额度）的原生住宅宽带出口进行无状态推理；所有代码读写与工具执行仍 100% 留在本地。

---

## 为什么做 EmberMesh？

| 对比维度 | 传统单机多号壳 / 公网 VPS 号池 | 🔥 EmberMesh（跨设备 P2P 算力借用网格） |
| :--- | :--- | :--- |
| **凭证物理位置** | 必须把 Token 拷贝到公司电脑或公网服务器 | **凭证绝对不出本机（Zero Token Sync）**，办公机零敏感文件落盘 |
| **出站网络指纹** | 异地机场 IP / 机房 IP 跳变极易触发高价订阅封号 | **100% 原生住宅出口**，请求永远从号主家里固定宽带发出 |
| **组网与权限门槛** | 需买公网 VPS + 域名，或需管理员装 TUN 虚拟网卡 | 内嵌用户态 **`tsnet`**，**零公网服务器、免管理员权限、物理网卡零端口暴露** |
| **国内直连与出海分流** | 开系统梯子导致国内两台机互相绕路海外 | **双通道代理物理隔离（Split-Proxy）**：国内设备直连 P2P，仅 AI 出海走本地代理 |
| **出借主权保护** | 号池无差别榨干，无法保护号主自用 | **三档出借主权**：`锁定` / `常规留底 (如15%)` / `仅借临期余量` + 并发上限 + **一键掐断** |

---

## 系统架构

```mermaid
flowchart LR
    AGENTS["多生态编程 Agent\n(Codex / Claude Code / Gemini CLI / Cursor / OpenCode / AGY)"]
    GW["借用端 EmberMesh\n本地网关 127.0.0.1:17890\n+ 内置 /mcp 服务\n+ ≤32MB 有界故障转移"]
    WG["Tailscale WireGuard E2EE\n(用户态 tsnet · 免提权 · 国内直连)"]
    GUARD["出借端主权守卫\nWhoIs / 搭子 HMAC-SHA256\n+ 15% 留底 / 仅临期 / 并发锁"]
    CPA["内嵌 CLIProxyAPI/v8 SDK\n127.0.0.1:17892\n(uTLS 指纹 + 协议互转 + 被动额度嗅探)"]
    UP["OpenAI / Anthropic / Google 官方上游"]

    AGENTS -->|"HTTP SSE / MCP"| GW
    GW <==>|"端到端加密流式透传"| WG <==>|"零物理端口监听"| GUARD
    GUARD --> CPA -->|"原生家庭宽带 / 独立出海代理"| UP
```

---

## 多 Agent 支持矩阵（按需即插即用）

无论你习惯用哪个编程 Agent，都可以点击客户端顶栏 **`配Agent`** 一键写入，或直接取用 [`integrations/`](./integrations/) 目录下的配置模板与插件（详见 [docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)）：

| Agent 客户端 | 协议入口 | 一键配置 | 实时查看“本机 vs 远端额度” | 配置模板 & 插件 |
| :--- | :--- | :---: | :--- | :--- |
| **Codex 桌面端 & CLI** | `/v1/responses`（自动禁 WS） | ✅ 全套 / 仅 MCP | `◱` 迷你置顶浮窗 + 内置 MCP 工具 | [`integrations/codex`](./integrations/codex/) |
| **Antigravity (AGY) 桌面端** | MCP App UI (`aux_pane`) | ✅ 原生插件 | **AGY 右侧边栏实时看板**（2s 自动刷新） | [`integrations/antigravity`](./integrations/antigravity/) |
| **Claude Code** | `/v1/messages` | ✅ 自动合并 | **终端底部原生 `statusLine`** + MCP | [`integrations/claude-code`](./integrations/claude-code/) |
| **Gemini CLI** | `/v1beta/*` | 环境变量复制 | `◱` 迷你置顶浮窗 + MCP 工具 | [`integrations/gemini-cli`](./integrations/gemini-cli/) |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | `/v1/chat/completions` | 通用 Base URL | `◱` 迷你置顶浮窗 + HTTP MCP + 托盘色点 | [`integrations/opencode-cursor-cline`](./integrations/opencode-cursor-cline/) |

### 四层实时“额度归属”可视化（零上下文污染）
- **迷你置顶悬浮胶囊（`◱`，`288×78`）**：任意拖动到 IDE/终端角落，🟢 **绿 = 本机额度**、🟠 **橙 = 另一台自有机**、🟣 **紫 = 搭子机**，发起推理时实时闪烁 `⚡推理中`。
- **主面板实时归属横幅 + 最近 15 次请求流水**：随时核对每一轮请求走了哪台机器、耗时与剩余百分比。
- **Agent 原生嵌入**：内置 `http://127.0.0.1:17890/mcp`（Streamable HTTP + MCP Apps）与只读 `GET /_embermesh/status`，支持 AGY 右侧边栏原生面板与 Claude Code 底部 `statusLine`。
- **系统托盘色点 & 本地诊断头**：托盘图标色点随本机/远端/被借用状态动态变化；网关响应附带 `X-EmberMesh-Node` 与 `X-EmberMesh-Quota-Source`。

---

## 快速上手

1. **家里主力机（出借端）**：
   - 运行 EmberMesh -> 点击顶栏登录 Tailscale 组网（免管理员权限）；
   - 点击 `🔑` 登录你的 Codex / Claude / Gemini 订阅（或一键导入 `~/.codex/auth.json`）；
   - 如需本地代理出海，点击 `⚙️` 填写 **AI 上游出站代理**（如 `socks5://127.0.0.1:7890`，不影响国内 `tsnet` 直连）；
   - 底部切换出借主权为 **`常规 (留15%)`** 或 **`⏳ 仅临期`**，点击 `☕` 开启防系统休眠。
2. **办公电脑 / 搭子电脑（借用端）**：
   - 运行单文件 EmberMesh（**无需登录任何 AI 账号**，零敏感凭证落盘）；
   - 同 Tailscale 账号自动免密互信；跨账号搭子互借可在 `⚙️` 填入双方约定的 **Pairing Secret（HMAC-SHA256）**；
   - 选择 **`手动指定`** / **`自动转移`** / **`🔥 临期优先（Smart Burn）`**，点击顶栏 **`配Agent`** 接入你的编程 Agent 即可使用。

---

## 从源码构建

### 环境要求
- Go `1.27.4+`（推荐 `1.27.5`）
- Node.js `22+` 与 `pnpm`
- Wails v3 CLI (`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0`)
- Linux (Ubuntu/Debian) 构建依赖：`sudo apt-get install -y build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev`

### 强制裁剪编译 Tags（物理禁用 Tailscale `logtail` 上报并大幅缩减体积）

```bash
TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"
```

### 运行全部单元测试

```bash
go test -v -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./internal/...
```

### 构建生产单二进制

```bash
# 1. 生成 Wails 绑定并构建前端 + 内嵌 MCP App UI
wails3 generate bindings -f "-tags ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -clean=true -ts -i
cd frontend && pnpm install && pnpm run build && cd ..

# 2. Windows (CGO_ENABLED=0，嵌入 Common-Controls v6 清单与图标资源)
wails3 generate syso -arch amd64 -icon build/windows/icon.ico -manifest build/windows/wails.exe.manifest -info build/windows/info.json -out wails_windows_amd64.syso
CGO_ENABLED=0 go build -tags "production,ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh.exe .
rm -f wails_windows_amd64.syso

# 3. macOS / Linux
go build -tags "production,ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" -trimpath -ldflags="-w -s" -o bin/embermesh .
```

---

## 安全与隐私承诺

- **物理网卡零暴露**：本地网关严格绑定 `127.0.0.1`；跨机接口仅存在于 `tsnet` 用户态虚拟网卡内存中。
- **零正文日志原则（Zero-Payload Logging）**：任何日志与统计均严禁记录 Prompt、代码片段、文件路径或模型回复内容。
- **无 Tailscale 日志外传**：编译期强制启用 `ts_omit_logtail` 且设置 `Logf: logger.Discard`。

## 文档索引

- 产品需求文档：[docs/PRD.md](./docs/PRD.md)
- 源码级技术规格与避坑手册：[docs/TECH_SPEC.md](./docs/TECH_SPEC.md)
- 多 Agent 接入与实时额度归属指南：[docs/AGENTS_GUIDE.md](./docs/AGENTS_GUIDE.md)

## 致谢（Acknowledgments）

EmberMesh 站在以下优秀开源项目的肩膀上构建，特此向相关作者与社区致谢：

- **[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)**（MIT）：提供同进程内嵌的多协议互转、隔离式多渠道 OAuth 托管、uTLS 指纹握手与实时限额响应头信号提取能力。
- **[Tailscale (`tsnet`)](https://github.com/tailscale/tailscale)**（BSD-3-Clause）：提供零公网服务器、免管理员权限的用户态 P2P 加密组网能力（底层网络栈基于 [wireguard-go](https://github.com/WireGuard/wireguard-go) 与 [gVisor](https://github.com/google/gvisor)）。
- **[Wails v3](https://github.com/wailsapp/wails)**（MIT）：提供轻量级跨平台单二进制原生系统托盘与 WebView 容器框架。
- **[MCP Apps SDK (`@modelcontextprotocol/ext-apps`)](https://github.com/modelcontextprotocol/ext-apps)**（MIT / Apache-2.0）：提供内置 `/mcp` 服务的交互式实时监控看板能力。
- **[React](https://github.com/facebook/react)**、**[Tailwind CSS](https://github.com/tailwindlabs/tailwindcss)** 与 **[Inter](https://github.com/rsms/inter)**：构建客户端界面与字体排版体验。

完整的第三方依赖仓库清单与许可证全文详见 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。

## License

本项目采用 [MIT](./LICENSE) 许可证发布；第三方开源组件版权与许可声明见 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。
