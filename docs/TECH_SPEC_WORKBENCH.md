# EmberMesh Studio 源码级技术架构规格与实施手册（Tech Spec v1.7）

> **文档版本**：v1.7（审阅修订：清理已移除的 AGY/MCP 残留与 `embermesh-local` 误述；补齐完备本地控制面 REST/SSE 契约与 `MeshSnapshot`/`PeerNode` 别名及审批字段；统一路由模型与严格 `manual` 防静默回落本机；修正 `/_s/<sid>` 前置鉴权顺序、补齐 Gemini URL 路径模型提取与顶层 JSON Token 扫描；改用 `cliproxy.GlobalModelRegistry` 内存直读模型列表；补齐 `//go:embed` 资源包化、`io.embermesh.app` 升级锁兼容、三端双产物打包、Viva `TitlebarInsets`/整文件 `DiffCodeLines`/`ui.TextArea`、`charm.land/cvt` 应答管道防死锁与 Turn 归属屏障对齐；v1.6：直达式新对话页与按项目分组会话列）  
> **更新日期**：2026-12-26  
> **配套产品文档**：[PRD_WORKBENCH.md](./PRD_WORKBENCH.md) · [交互原型](./embermesh-studio-prototype.html) · [PRD.md](./PRD.md) · [TECH_SPEC.md](./TECH_SPEC.md) · [PLAN_VIVA_MIGRATION.md](./PLAN_VIVA_MIGRATION.md)  
> **前置基线**：[PLAN_VIVA_MIGRATION.md Step 5](./PLAN_VIVA_MIGRATION.md#L219-L234) 已收口（当前主干 `go.mod` 已无 `wails/v3`，`frontend/`、`internal/mcpserver` 与 AGY 插件已移除），直接在纯 Go 主干上实施  
> **适用技术栈**：`Go 1.27.4+` + `github.com/vivaui/viva v0.7.1`（全端统一 GPU 原生 UI）+ `tailscale.com/tsnet v1.106.8` + `CLIProxyAPI/v8 v8.1.37` + `github.com/gofrs/flock v0.13.1` + `github.com/aymanbagabas/go-pty v0.2.3` + `charm.land/cvt v1.1.0` + `github.com/alecthomas/chroma/v2 v2.27.0`（100% 纯 Go，零 Wails / 零 WebView2 / 零 Node.js 日常构建依赖）

---

## 1. 同仓双形态纯 Go 工程结构与编译编排

### 1.1 为什么全端（托盘 + Studio 工作台）都用 `vivaui/viva v0.7.1`？

经逐包核验 `github.com/vivaui/viva@v0.7.1` 真实源码，Viva 并非仅能画表单和小托盘，而是**原生内置了整套现代 IDE / AI Agent 工作台级 GPU 控件**：
* **代码审查与编辑**：`ui/codeeditor.DiffView`（`components.CodeDiff` + `components.DiffCodeLines(left, right)` 原生支持整文件行对齐的 `SideBySide` / `Stacked` / `Unified` 三种 Diff 视图、`CodeDiffResult.Hunks()` 定位、`CodeDiffGutterAction` 行/块级按钮及语法高亮回调）、`ui/codeeditor.MergeView`、`ui/codeeditor.View` + `FindBarView`；
* **AI 流式对话与 Markdown**：`ui/messagescroller`（虚拟流式对话滚动与回顶/回底跳钮）、`components.Bubble`、`ui/markdown`（零分配热绘缓存、代码块高亮、表格、选区复制）、`ui.TextArea`（多行 IME 输入，配合光标 `@` 词元检测与 `ui.Popover` 实现文件引用补全；注：`ui/mentions.View` 仅封装单行 `ui.TextField`）；
* **工作台骨架与交互**：`ui.Splitter`（可拖拽三栏/底栏分屏）、`ui/sidebar`、`ui.Tree`（项目与 Worktree 树）、`ui/editabletabs`（多标签终端与面板）、`ui/command`（`Ctrl+K` / `Cmd+K` 命令面板）、`ui.Popover`、`ui.Drawer`、`ui.Dialog`；
* **原生终端表面契约**：底层已原生实现 `gfx.RoleTerminal` 焦点路由、`window.TextInputContext.Terminal`、`AltSendsEscape`、原始控制键（`Ctrl+C` / 方向键 / `Tab` / `F5`）与光标格内 CJK IME 合成；
* **无头 UI 自动化测试**：`github.com/vivaui/viva/headless` 让整个 Studio 工作台和简单模式托盘都能直接在 `go test`（含 Linux CI）中无 GPU 跑完交互断言。

由此带来的工程红利极其显著：
1. **彻底卸除双栈包袱**：依托 `PLAN_VIVA_MIGRATION.md` 前置收口，`go.mod` 已无 `Wails v3` 与 React / Vite / Tailwind / pnpm 前端构建链路（内置 MCP 服务与 Antigravity 侧边栏插件亦已整体移除）；
2. **托盘与工作台通过 `ui.MeshController` 接口 100% 共享 `internal/ui` 视觉组件**：将现有 `internal/ui` 中对 `*app.AppService` 的直接调用解耦为 `ui.MeshController` 接口——托盘模式（与 Studio `Embed` 模式）传入进程内 `AppService`，Studio `Attach` 模式传入 `RemoteNodeBridge`；深浅三态主题、`NodeCard`、5h 进度条、本机主权出借栏、凭证导入、网络配对与合规确认弹窗只需写一次，双端零重复代码；
3. **严格隔离两类窗口系统属性、内嵌资源与三端打包元数据**：
   * **窗口形态与标题栏安全边距**：托盘专用的无边框悬浮窗（`app.WindowFrameless`）及隐藏任务栏/Dock 平台补丁（Windows `WS_EX_TOOLWINDOW`、macOS `NSApplicationActivationPolicyAccessory`）严格封装在 `internal/ui/tray_platform_*.go`，仅由 `embermesh-node` 调用；`embermesh-studio` 使用 **`app.WindowCustomTitlebar`（`Width: 1280, Height: 800, MinWidth: 960, MinHeight: 640, TitlebarHeight: 42`）**，通过 `WindowControls` 注入随深浅主题切换的系统按钮配色，并在顶栏 `ui.Row()` 调用 `leading, trailing := ui.TitlebarInsets()` 预留红绿灯（macOS 左侧）与 Viva 自绘最小化/最大化/关闭按钮（Windows/Linux 右侧）安全边距，完整保留任务栏图标、macOS Dock 图标、`Alt+Tab` 切换与 Windows 11 Snap Layouts 分屏贴靠；
   * **内嵌图标包化（规避 Go `//go:embed` 禁止 `..` 路径限制）**：现有根目录 `main.go` 直接 `//go:embed build/trayicon.png`，拆分为 `cmd/embermesh-node` 与 `cmd/embermesh-studio` 后无法跨父目录 embed，统一迁入 `internal/ui/assets` 导出 `TrayIconPNG` 与 `AppIconPNG`；
   * **三端双产物打包隔离**：macOS 为 Studio 提供独立的 `build/darwin/Info-studio.plist`（**严禁设置 `LSUIElement=true`**，`CFBundleIdentifier` 设为 `io.embermesh.studio`），与托盘 `build/darwin/Info.plist` 彻底分离；Windows NSIS 安装包同时打包 `embermesh-node.exe`（并生成/保留 `embermesh.exe` 兼容入口衔接存量开机自启）与 `embermesh-studio.exe`，双二进制均经 `build/windows/patchres` 注入图标与 DPI Manifest；同步清理 `build/linux/nfpm/nfpm.yaml` 中历史遗留的 WebKitGTK 依赖声明。

### 1.2 目标目录布局（单仓库 · 纯 Go 单 `go.mod` · 双 `cmd/` 入口）

基于当前仓库已完成 [internal/app/service.go](../internal/app/service.go) 去 Wails 化解耦的基础，将根入口演进为标准纯 Go 多产物架构，**严禁使用双长期分支维护两套形态**：

```text
embermesh/
├── go.mod                                    # 纯 Go 单 Module（viva v0.7.1 + go-pty + charm.land/cvt + chroma/v2）
├── Taskfile.yml                              # 纯 Go 编排 build:node / build:studio / package / test（零 Node/pnpm 依赖）
├── build/
│   ├── darwin/Info.plist & Info-studio.plist # 托盘 (LSUIElement=true) 与 Studio (标准桌面应用) 独立 Bundle 元数据
│   ├── windows/                              # patchres PE 资源注入 + NSIS 双产物安装包 (保留 embermesh.exe 兼容入口)
│   └── linux/                                # 纯 Go X11/Vulkan 双产物打包配置（清理旧 WebKitGTK 依赖）
├── cmd/
│   ├── embermesh-node/
│   │   └── main.go                           # 产物 1：简单模式托盘小进程（单实例锁 io.embermesh.app + --silent）
│   └── embermesh-studio/
│       └── main.go                           # 产物 2：EmberMesh Studio 原生 GPU 工作台（单实例锁 io.embermesh.studio）
├── integrations/                             # 现有 Claude Code / Codex / Gemini CLI / OpenCode 集成示例原样保留
└── internal/
    ├── config/                               # 配置持久化（复用 ThemeMode / 路由 / 出借 / 审批列表，新增 NodeAliases 节点别名）
    ├── mesh/                                 # tsnet 生命周期、双代理隔离、WhoIs/HMAC 鉴权（零改动）
    ├── cpa/                                  # 内嵌 CLIProxyAPI/v8 SDK & 本机凭证探测（零改动）
    ├── quota/                                # 5h/周额度采集（扩展 OutboundRecord.SessionID、内存直读 AvailableModels、PeerNode.Alias/IsApproved）
    ├── gateway/                              # [重点扩展] /_s/<sid> 前置会话鉴权与路由、model@node 虚拟模型、完备本地控制面
    ├── app/                                  # [轻量扩展] 会话路由表、SSE 订阅总线、kernel.lock 与 runtime.json 控制令牌
    ├── keepawake/                            # 防休眠（零改动）
    ├── agentcfg/                             # 外部 CLI 一键配置片段生成与写入（零改动）
    ├── ui/                                   # [共享 Viva 组件库] 面向 ui.MeshController 接口，托盘与 Studio 双端复用
    │   ├── assets/                           #   内嵌 Inter 字体、trayicon.png 与 appicon.png（供双 cmd/ 直接引用）
    │   ├── backend.go                        #   ui.MeshController 接口（1:1 覆盖共享视图所需的全部查询与写操作）
    │   ├── theme.go                          #   EmberTheme（gfx.Theme + 深/浅/跟随系统 EmberPalette）
    │   ├── fonts.go / icons.go / widgets.go  #   内嵌 Inter 字体、21 个矢量图标、分段器/进度条/卡片原语
    │   ├── view_node_card.go                 #   算力节点与多池 5h/周进度条卡片
    │   ├── view_accounts.go / view_network.go#   本机凭证导入、OAuth 轮询、网络与搭子配对设置视图
    │   ├── modal_compliance.go               #   首次外部节点保密合规确认弹窗
    │   └── tray_controller.go / platform_*   #   [仅托盘调用] StatusItem、Mini HUD 与 WS_EX_TOOLWINDOW / Accessory 补丁
    └── workbench/                            # [全新纯 Go 包] 仅被 cmd/embermesh-studio 引入的工作台引擎与界面
        ├── service.go                        #   StudioService 核心编排（纯 Go 进程内直调，零 IPC 桥接）
        ├── bridge/                           #   Attach-or-Embed 控制面桥接（EmbeddedBridge + RemoteNodeBridge）
        ├── harness/                          #   第三方 Agent 统一驱动（claude / codex / antigravity / acp）
        ├── worktree/                         #   Git Worktree 多线程管理、fsnotify 监听、Diff 解析与外部 IDE 唤起
        ├── pty/                              #   纯 Go 跨平台 PTY 管理器（Windows ConPTY + Unix PTY）
        ├── termview/                         #   纯 Go VT100/ANSI 状态机 + Viva gfx.RoleTerminal 原生 GPU 终端控件
        ├── highlight/                        #   纯 Go chroma/v2 语法高亮适配器（直喂 CodeDiff 与 MarkdownView）
        ├── procutil/                         #   跨平台子进程树回收（Windows Job Object / Unix Process Group）
        ├── store/                            #   纯本地 JSON + JSONL 会话与项目持久化（零云端、零 CGO）
        └── ui/                               #   Studio Viva 原生界面（AgentRail / Sidebar / Chat / Composer 算力条 / Diff / Terminal）
```

### 1.3 系统分层交互全景图

```mermaid
flowchart TB
    subgraph Studio["cmd/embermesh-studio (100% 纯 Go · Viva v0.7.1 原生 GPU 工作台)"]
        WUI["workbench/ui + internal/ui\n(ui.Splitter / MessageScroller / Markdown / CodeDiff / RoleTerminal / 算力条)"]
        WSVC["workbench.StudioService (进程内直调 · 零 JSON IPC)"]
        WT["workbench/worktree\n(Git Worktree + fsnotify + Diff + chroma/v2)"]
        HARNESS["workbench/harness\n(Claude / Codex / Antigravity / ACP)"]
        PTY["workbench/pty + termview\n(go-pty ConPTY/Unix PTY + 纯 Go VT100)"]
        STORE["workbench/store\n(本地 index.json + threads/*.jsonl)"]
        BRIDGE["workbench/bridge\n(Attach-or-Embed 控制面桥接)"]
    end

    subgraph Agents["本机原版第三方 Agent 子进程 (cwd = 独立 Worktree)"]
        CC["claude --output-format stream-json"]
        CDX["codex app-server"]
        AGY["agy acp / 通用 ACP"]
    end

    subgraph Core["EmberMesh 核心内核 (运行于 embermesh-node 托盘进程 或 Studio 进程内嵌入)"]
        CTL["127.0.0.1:17890/_embermesh/control/*\n(Bearer control_token + SSE 快照流)"]
        GW["internal/gateway (:17890)\n/_s/<sessionID> 会话路由 + ≤32MB 故障转移"]
        APP["internal/app.AppService\n(Quota / Lending / Config)"]
        MESH["internal/mesh (tsnet E2EE) + internal/cpa (CLIProxyAPI/v8)"]
    end

    WUI <-->|"Go 结构体直调 + Delivery.PostLatest 重绘"| WSVC
    WSVC --> WT & HARNESS & PTY & STORE & BRIDGE
    HARNESS <-->|"stdin/stdout NDJSON / JSON-RPC 2.0"| CC & CDX & AGY
    CC & CDX & AGY -->|"BASE_URL=http://127.0.0.1:17890/_s/<sid>"| GW
    BRIDGE <-->|"Attach: Loopback HTTP+SSE\nEmbed: 进程内直调"| CTL
    CTL --> APP
    GW <--> APP
    APP --> MESH
```

### 1.4 编译约束与 Mandatory Build Tags

1. **强制保留 Tailscale 裁剪 Tags**（沿用 [TECH_SPEC.md](./TECH_SPEC.md#L33-L45) 红线，物理禁用 `logtail`）：
   ```bash
   TS_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"
   ```
2. **Windows / Linux 全链路 `CGO_ENABLED=0`（纯 Go 一键交付）**：
   * GUI 渲染走 `github.com/vivaui/viva v0.7.1`（Windows 通过 `purego` 调 Win32 + D3D11 + DirectWrite；Linux 通过 `purego` 调 X11/Wayland + Vulkan + Pango，无 WebKitGTK/GTK4 依赖；仅 macOS 使用 `CGO_ENABLED=1` 对接 Cocoa + Metal）；
   * PTY 依赖锁定纯 Go 库 **`github.com/aymanbagabas/go-pty v0.2.3`**（`golang.org/x/sys/windows` 调用 `CreatePseudoConsole`）；
   * 终端 VT100/ANSI 状态机锁定纯 Go 库 **`charm.land/cvt v1.1.0`**（`github.com/charmbracelet/x/vt` 的正式纯 Go 后继模块）；
   * 语法高亮锁定纯 Go 库 **`github.com/alecthomas/chroma/v2 v2.27.0`**（200+ 语言零 CGO 词法着色，直接映射到 `components.CodeEditorRun` 与 `markdown.CodeRun`）；
   * 文件监听与内核锁直接复用 `go.mod` 中已有的 `github.com/fsnotify/fsnotify v1.10.1` 与 `github.com/gofrs/flock v0.13.1`（首次直接 import 后执行 `go mod tidy` 提升为直接依赖）；
   * 本地存储采用原子 `index.json` + 追加式 `threads/<id>.jsonl`，Git 操作通过本机 `git` CLI 封装（零 CGO SQLite / `libgit2`）。
3. **新增外部依赖准入评估（遵循 `AGENTS.md` 依赖引入规范，落盘时同步更新 `THIRD_PARTY_NOTICES.md`）**：

   | 模块路径与锁定版本 | 许可证 | 纯 Go (`CGO_ENABLED=0`) | 引入必要性与成熟度评估 |
   | :--- | :---: | :---: | :--- |
   | `github.com/aymanbagabas/go-pty v0.2.3` | MIT | ✅ Windows ConPTY / Unix PTY 全纯 Go | 标准库无跨平台 PTY（尤其 Windows ConPTY 管道与属性表生命周期繁琐）；Charm 生态核心维护，广泛用于跨平台终端工具 |
   | `charm.land/cvt v1.1.0` | MIT | ✅ 100% 纯 Go | 完整支持 VT100/ANSI 转义序列、256/TrueColor 单元格网格与光标/屏幕模式，免除手写易出错的终端状态机 |
   | `github.com/alecthomas/chroma/v2 v2.27.0` | MIT | ✅ 100% 纯 Go | Go 社区事实标准词法高亮库（Hugo 等采用），零 CGO 即可同时服务 `CodeDiff` 与对话 `Markdown` 代码块 |

4. **双产物极简纯 Go 构建命令**：
   ```bash
   # 产物 1：简单模式托盘小进程 (Windows CGO_ENABLED=0)
   CGO_ENABLED=0 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh-node.exe ./cmd/embermesh-node

   # 产物 2：EmberMesh Studio 多 Agent 算力工作台 (Windows CGO_ENABLED=0)
   CGO_ENABLED=0 go build -tags "$TS_TAGS" -trimpath -ldflags="-w -s -H windowsgui" -o bin/embermesh-studio.exe ./cmd/embermesh-studio
   ```

---

## 2. 核心改造一：`internal/gateway` 会话级路由与虚拟模型后缀

### 2.1 为什么采用 `/_s/<sessionID>` 而非静态 `/_node/<nodeID>`？

第三方 Agent 长驻子进程（`claude --input-format stream-json`、`codex app-server`、`agy acp`）只在进程启动时读取一次 `BASE_URL` 环境变量或 `--config` / `--settings` 参数。
* 若直接注入静态路径 `/_node/home-pc`，用户在对话中途想把算力从 `Home-PC` 切到 `🔥 Smart Burn` 或 `Partner-Alex` 时，就必须杀掉并重启 Agent 子进程；
* 注入**可变会话路由锚点 `http://127.0.0.1:17890/_s/<sessionID>`** 后，子进程全程无感，用户在输入框底部点击切换节点仅需微秒级更新内存表 `SessionRouteStore[sessionID]`，**下一轮推理立即生效，0 重启、0 上下文丢失**！

同时，为了兼容外部未集成控制面的客户端（如 Cursor、OpenCode、Zed、Cindy、终端脚本），网关也一并支持**无状态直连路径 `/_node/<selector>/...`** 与 **虚拟模型后缀 `model@selector`**。

### 2.2 网关入口鉴权与路由优先级规则

在 [internal/gateway/local.go](../internal/gateway/local.go) 的 `LocalServer.ServeHTTP` 中，必须按以下严格顺序执行安全校验、前缀剥离与鉴权（**注意 `/_s/<sid>` 使用独立随机会话令牌，必须先于全局 `LocalGatewayAPIKey` 分流校验，避免用户配置非空全局 Key 时误拒 Studio 会话**）：

1. **回环 `Host` 白名单 + 分层 `Origin` 校验**（含 `/_embermesh/status`，详参 §3.2）；
2. **控制面路由分流**：`/_embermesh/control/*` 交由 `control_auth.go` 校验 `Bearer <control_token>`；`/_embermesh/status` 返回公开只读运行态摘要；`/mcp*` 保持 `410 Gone`；WebSocket 升级保持 `426 Upgrade Required`；
3. **路径前缀剥离与分流鉴权**：
   * 若匹配 `/_s/<sid>[~term]/...`：查 `SessionRouteStore[sid]`，使用常量时间比对请求携带的 `session_token`（`Authorization: Bearer` / `X-Api-Key` / `X-Goog-Api-Key`），校验失败直接返回 `401`，**不再检查全局 `cfg.LocalGatewayAPIKey`**；
   * 其余路径（`/_node/<selector>/...` 或普通 `/v1/*`、`/v1beta/*`）：当 `cfg.LocalGatewayAPIKey != ""` 时执行现有 `checkLocalAPIKey` 校验；
4. **协议与模型嗅探（基于剥离前缀后的 `forwardPath`）及虚拟模型后缀剥离**：

| 路由方式 | 请求示例 | 适用场景 | 优先级 |
| :--- | :--- | :--- | :---: |
| **1. 会话级可变路由** | `POST /_s/sess_01j9x.../v1/messages`<br>`POST /_s/sess_01j9x~term/v1/responses` | EmberMesh Studio 线程动态算力选择（`~term` 后缀标识内置终端派生流量，共享策略但隔离归属统计） | 最高 |
| **2. 路径级无状态定向** | `POST /_node/smart-burn/v1/responses`<br>`POST /_node/home-pc/v1/messages` | 外部脚本 / 自定义终端按窗口硬绑定节点或策略（`smart-burn` 与 `smart_burn` 等价兼容） | 次高 |
| **3. 虚拟模型名后缀** | JSON 顶层 `"model": "claude-sonnet-4-6@home-pc"` 或 Gemini 路径 `/v1beta/models/gemini-2.5-pro@home-pc:streamGenerateContent` | Cursor / OpenCode / Zed / Cherry Studio 等外部工具直接在模型框选节点（大小写及 `-`/`_` 不敏感） | 中 |
| **4. 全局默认配置** | `POST /v1/messages`（无前缀、无 `@` 后缀） | 简单模式托盘（原版 Codex / Claude Code / Antigravity CLI / Gemini CLI），完全向后兼容 | 兜底 |

### 2.3 核心 Go 数据结构与 UI 策略映射规范（`internal/gateway/session_route.go`）

```go
package gateway

import "sync"

type SessionRouteScope string

const (
	SessionScopeInherit   SessionRouteScope = "inherit"    // 跟随托盘全局配置
	SessionScopeManual    SessionRouteScope = "manual"     // 严格锁定指定节点（目标离线/不可用时返回 503，绝不静默回退本机）
	SessionScopeFailover  SessionRouteScope = "failover"   // 优先指定节点，429/锁机/离线时自动转移至其他已授权可用节点
	SessionScopeSmartBurn SessionRouteScope = "smart_burn" // 自动优先燃烧最快重置的已授权活跃窗口（自带跨机自动转移）
)

type SessionRoutePolicy struct {
	SessionID                  string            `json:"session_id"`
	Scope                      SessionRouteScope `json:"scope"`
	TargetNodeID               string            `json:"target_node_id,omitempty"`
	AllowCrossProtocolFallback *bool             `json:"allow_cross_protocol_fallback,omitempty"`
	Label                      string            `json:"label,omitempty"`         // 仅用于本机 UI 标识（绝不发往远端）
	SessionToken               string            `json:"session_token,omitempty"` // 32B 随机十六进制会话令牌（仅 PUT 注册写入；GET /sessions 强制置空脱敏）
	UpdatedAtUnix              int64             `json:"updated_at_unix"`
}

type SessionRouteStore struct {
	mu       sync.RWMutex
	policies map[string]SessionRoutePolicy
}
```

**统一选择器交互到 `SessionRoutePolicy` 的精确映射**（消除独立开关歧义）：
* 用户点选某台具体机器与模型 `(nodeID, modelID)`：前端按当前线程的「自动转移」开关状态写入——开启（默认）则 `Scope = SessionScopeFailover, TargetNodeID = nodeID`；关闭则 `Scope = SessionScopeManual, TargetNodeID = nodeID`；
* 用户点选「临期优先 (Smart Burn)」：写入 `Scope = SessionScopeSmartBurn`（`router.go` 按活跃重置时间排序全部已授权候选并支持首字节前自动转移，UI 上将「自动转移」显示为已包含锁定态，不提供矛盾的关闭态）。

### 2.4 网关源码级改造点（`internal/gateway/local.go` & `router.go` & `protocol.go` & `quota/types.go`）

1. **路径剥离与 `forwardPath` 显式透传（`stripRoutePrefix`）**：
   * 识别 `/_s/<rawSessionKey>/...` -> 若 `<rawSessionKey>` 带 `~term` 后缀则拆出 `sessionID` 与 `source = "terminal"`（否则 `source = "agent"`），同时将 `forwardPath` 还原为剥离前缀后的标准上游路径（如 `/v1/messages`、`/v1/responses`、`/v1beta/models/...`）；同理剥离 `/_node/<selector>/...`；
   * **修复 `dispatchCandidate` 路径透传**：将 `local.go` 中的 `dispatchCandidate` 签名显式改为接收 `forwardPath string`（替代原先直接读取未剥离的 `orig.URL.Path`），并原样保留 `orig.URL.RawQuery`（如 Gemini 的 `?alt=sse`）；
   * **协议嗅探改用 `forwardPath` 并补齐 Gemini URL 路径模型提取**：现 `local.go` 步骤 3 直接传 `r.URL.Path`，且 `protocol.go` 对 `/v1beta/models/<model>:<action>` 未解析路径模型名（导致 `meta.Model` 为空）。改造后一律调用 `DetectRequestMeta(r.Method, forwardPath, prefixBuf)`，并在 `/v1beta/models/` 分支从 URL 路径提取 `<model>` 填入 `meta.Model`，确保 Antigravity CLI（及任意 `/v1beta` 客户端）回合归属脚标准确展示模型名（如 `gemini-4-neon-high`）。
2. **先剥离虚拟模型后缀再做渠道推断 + 顶层 JSON / Gemini 路径双安全改写（`rewriteVirtualModel`）**：
   * **顺序铁律（防渠道误判）**：对提取到的 `rawModel` 先检测末尾 `@<selector>`（`strings.ToLower` 并将 `-` 归一化为 `_`，使 `@smart-burn` 与 `@smart_burn` 等价），**用剥离后的纯净 `cleanModel` 执行 `inferProviderFromModel`**，防止主机名含 `"claude"` / `"gemini"`（如 `gpt-5.3@alex-claude-mac`）误导渠道归类；
   * **双载体安全改写（严禁朴素 `strings.Index` 误伤用户 Prompt 正文）**：
     * **Gemini URL 路径载体**：若 `forwardPath` 形如 `/v1beta/models/<cleanModel>@<selector>:<action>`，直接将 `forwardPath` 改写为 `/v1beta/models/<cleanModel>:<action>`，零请求体缓冲、零 `ContentLength` 变化；
     * **JSON Body 载体**：仅对 JSON 推理路径（`/v1/messages`、`/v1/responses`、`/v1/chat/completions`、`/backend-api/codex/*`）扫描**最外层 JSON 对象深度为 1 的 `"model"` 键值字节区间**（用 `encoding/json.NewDecoder` 追踪括号深度跳过 `"messages"`/`"input"`/`"tools"` 嵌套结构，绝不触碰用户消息字符串内巧合出现的 `"model":"x@y"`）；
     * **流式直通 `ContentLength` 修正**：`canRetry == true` 时在 `bufferedBody` 精准替换顶层 `"model"` 值并以 `int64(len(bufferedBody))` 为 `contentLength`；单候选流式直通时（前 `4096` 字节未见顶层 `"model"` 且启用了虚拟模型路由时最多扩展预读至 `256 KiB`，超限未见则直接流式透传，不退化为 32 MiB 缓冲），替换预读块中的顶层 `"model"` 值并在 `r.ContentLength > 0` 时同步传入 `r.ContentLength - int64(deltaBytes)`；
   * 当下游调用 `GET /v1/models` 且用户开启虚拟模型暴露选项时，在原生模型列表基础上可选追加 `<model>@smart-burn` 与 `<model>@<online-approved-peer-alias-or-hostname>` 虚拟条目。
3. **构造请求级有效配置 `effCfg`、严格 `manual` 防静默回落本机与全模式外部合规强拦截**：
   * `effCfg := cfg.Clone()`（深拷贝防共享 map 竞争，不污染全局 `cfg`）；若命中非 `inherit` 的 `SessionRoutePolicy`、`/_node/<sel>` 或 `@<sel>`，覆写 `effCfg.RoutingMode` 与 `effCfg.TargetNodeID` 并**置空 `effCfg.ProviderRoutes = nil`**（避免极简托盘的按渠道分流覆盖高优先级的会话/路径/虚拟模型路由；`SessionScopeInherit` 则原样保留 `ProviderRoutes`）后再调用 `SelectCandidates`；
   * **修复 `manual` 模式远端离线静默偷烧本机漏洞（`router.go`）**：现 `SelectCandidates` 在 `RoutingModeManual` 下若远端 `target` 不在线或未匹配到时，会静默回退返回 `IsSelf: true`。改造后：凡显式指定了非本机目标且处于 `manual` 模式（含 `SessionScopeManual`、`/_node/<peer>`、`model@<peer>`），若目标节点离线、不存在或无可用渠道，直接返回空候选并由 `ServeHTTP` 响应 `503 {"error":{"type":"target_node_unavailable","node_id":"..."}}`，绝不违背用户锁定意图静默消耗本机额度；
   * **修复 `SelectCandidates` 全模式合规漏洞（`router.go`）**：
     * 在 `collectEligibleCandidates`（服务于 `failover` 与 `smart_burn`）中新增 `cfg config.Config` 入参；对每个远端节点 `p`，**若 `!cfg.IsExternalNodeApproved(p.NodeID) && !cfg.IsExternalNodeApproved(p.Hostname)`，直接跳过该节点**，杜绝未获用户保密确认的远端机在 `smart_burn` / `failover` 下被静默命中；
     * **确认标识统一**：`ApproveExternalNode` 一律先解析为 `NodeID` 再落盘；过滤时兼容匹配历史遗留的 Hostname 条目，并在启动时按在线节点将其迁移为 `NodeID`；
     * **存量用户迁移（防升级后远端节点静默消失）**：升级后首次启动时，若 `RoutingMode ∈ {failover, smart_burn}` 且存在在线未确认远端节点，`MeshSnapshot.PendingComplianceNodeIDs` 标记待确认列表，托盘 / Studio 弹出一次性**批量合规确认**（可逐个勾选并调 `POST /_embermesh/control/approve-nodes`）；确认前这些节点不参与自动候选，并在节点卡片上标注“待确认”；
     * 当 `manual`、`/_node/<peer>` 或 `model@<peer>` **显式指定**了 `BlockedNodeIDs` 中或尚未列入 `ApprovedExternalNodeIDs` 的外部节点时，网关在 `ServeHTTP` 入口直接拦截并返回 `403 {"error":{"type":"compliance_confirm_required","node_id":"..."}}`，前端捕获后自动弹出共享合规确认弹窗。
4. **会话级零污染归属追踪、内存直读模型清单与节点别名/审批快照同步（`internal/quota` & `internal/config` & `internal/app`）**：
   * `quota.OutboundRecord` 新增 `SessionID string` 与 `Source string`（`"agent"` | `"terminal"`）；`quota.FailoverEvent` 新增 `SessionID string`；
   * **零 HTTP 开销内存直读 `AvailableModels`**：利用 `CLIProxyAPI/v8/sdk/cliproxy` 已公开导出的 **`cliproxy.GlobalModelRegistry().GetModelsForClient(auth.ID)`**，在 `Collector.BuildSelfNodeStatus` 聚合每个 `*coreauth.Auth` 时直接在进程内按凭证精确提取模型 ID 列表，分别填入 `quota.ProviderStatus.AvailableModels []string` 及 Antigravity 各子池 `quota.QuotaPool.AvailableModels []string`（彻底规避轮询扁平 `/v1/models` 无法区分 Claude OAuth 与 Antigravity `claude_gpt` 子池的歧义；旧版对端未返回该字段时 Studio 按渠道内置默认模型清单兜底；单模型余量百分比直接继承所属 `ProviderStatus` 或 `QuotaPool` 的窗口余量）；
   * `config.Config` 新增本地自定义节点别名映射 `NodeAliases map[string]string`（`json:"node_aliases,omitempty"`，键为 `node_id` 或 `"self"`），在 `Normalize()` 中做去空白与空值清理；网关解析 `/_node/<selector>` 与 `model@<selector>` 时按 **`NodeID` 精确匹配 > 本地 `NodeAliases`（忽略大小写）> `Hostname`** 顺序解析；
   * **快照同步补齐**：`quota.PeerNode` 新增 `Alias string`（`json:"alias,omitempty"`）与 `IsApproved bool`（`json:"is_approved"`），`app.MeshSnapshot` 新增 `NodeAliases map[string]string` 与 `PendingComplianceNodeIDs []string`，使 `Attach` 模式下的 Studio 仅凭 SSE `snapshot` 事件即可实时同步节点重命名、审批状态与批量迁移提示；
   * `LocalServer.ServeHTTP` 在响应头附加 `X-EmberMesh-Session: <sessionID>`，并通过 `OnOutboundStart` / `OnFailover` 回调将 `sessionID` 与 `source` 传回 `AppService` -> 经 SSE 推送至 Studio `Harness` 层的**回合归属聚合器**。

---

## 3. 核心改造二：双向 Attach-or-Embed 控制面与内核互斥协议（`embermesh-node` ↔ `embermesh-studio`）

### 3.1 双单实例锁、内核互斥锁（`kernel.lock`）与跨平台安全令牌（`runtime.json`）

1. **进程单实例锁分离（保持托盘旧版升级锁名兼容）**：
   * `cmd/embermesh-node` **继续沿用既有锁名 `singleinstance.SingleInstanceWithOptions("io.embermesh.app", ...)`**（确保从 v0.1 `embermesh.exe` 升级期间，若旧版托盘仍在运行能被直接唤醒互斥，杜绝新旧两代托盘因锁名不同同时运行冲撞 `:17890` 与 `tsnet`）；
   * `cmd/embermesh-studio` 使用独立锁名 `singleinstance.SingleInstanceWithOptions("io.embermesh.studio", ...)`；
   * 两者互不阻塞启动，且各自双击二次启动时均可在 `<50ms` 内唤醒自身已有窗口。
2. **内核持有者非阻塞文件锁（`<AppDataDir>/kernel.lock`）**：
   * 直接复用 `go.mod` 中已有的 **`github.com/gofrs/flock`**（当前为间接依赖，需提升为直接依赖）对 `<AppDataDir>/kernel.lock` 执行 `TryLock()`；
   * **加锁红线**：任何进程在未成功持有 `kernel.lock` 前，**严禁调用 `mesh.NewNode` 或 `cpa.NewEmbeddedEngine`**（防止后启动进程执行 `os.WriteFile(cpaConfigPath, "{}\n")` 冲掉在途实例的 `cpa-config.yaml` 与随机 `InternalMgmtKey`，或引发 `tsnet` 状态锁冲突）；
   * **待命方等锁机制**：`gofrs/flock` 不提供锁释放通知，待命进程（如附着中的 `embermesh-node`）在后台协程以 1 s 间隔轮询 `TryLock()`，同时监听宿主 SSE 断开事件，断开时立即补试一次；宿主崩溃时操作系统自动释放文件锁（Windows `LockFileEx` / Unix `flock`），无需清理陈旧锁文件，但 `runtime.json` 需通过 `ping` 探活判定是否陈旧。
3. **跨平台真实用户级权限保护的 `runtime.json`**：
   * 成功持有 `kernel.lock` 并完成 `127.0.0.1:<port>` 监听的内核宿主，在 `<AppDataDir>/runtime.json` 原子写入（临时文件 + `os.Rename`）：
     ```json
     {
       "pid": 18420,
       "role": "node",
       "version": "0.2.0",
       "gateway_addr": "127.0.0.1:17890",
       "control_token": "9f3b...64位随机hex...",
       "started_at_unix": 1798255200
     }
     ```
   * **跨平台 ACL 加固（解决 Windows `0600` 无效问题）**：
     * macOS / Linux：目录 `0700` + 文件 `0600`；
     * **Windows（纯 Go `golang.org/x/sys/windows`）**：由于 Go 在 Windows 上 `0600` 不设置 NTFS DACL，必须通过 `OpenProcessToken` 获取当前登录用户 `TOKEN_USER` SID，调用 `SetEntriesInAcl` + `SetNamedSecurityInfo(..., SE_FILE_OBJECT, DACL_SECURITY_INFORMATION|PROTECTED_DACL_SECURITY_INFORMATION, ...)` 为 `<AppDataDir>` 与 `runtime.json` 写入**阻断继承且仅当前用户 SID 完全控制**的 DACL；
   * 宿主退出 `Shutdown()` 时，先校验文件内 `pid == os.Getpid()` 再删除 `runtime.json`，最后释放 `kernel.lock`。

### 3.2 控制面安全中间件（`internal/gateway/control_auth.go`）

`/_embermesh/control/*` 暴露写操作（切路由、改出借策略、掐断外部借用、写入会话路由），必须实施四重回环防御：
1. **严格回环监听**：仅绑定 `127.0.0.1`，物理网卡不可达；
2. **Host 白名单校验**：`r.Host` 必须为 `127.0.0.1:<port>` 或 `localhost:<port>`（防 DNS Rebinding）；
3. **跨源浏览器拦截**：若请求携带非空 `Origin` Header，直接返回 `403 Forbidden`（阻断任意浏览器标签页通过 JS 发起本地 CSRF，Go 原生 `http.Client` 不发 `Origin`）；
4. **常量时间令牌校验**：`Authorization: Bearer <control_token>` 使用 `subtle.ConstantTimeCompare` 校验。

**全网关分层 `Host` 与 `Origin` 防护（兼顾第三方桌面客户端兼容性）**：
* `LocalServer.ServeHTTP` 入口对**全部端点**（含 `/_embermesh/status`、`/v1/*`、`/v1beta/*`、`/_s/*`、`/_node/*`）统一执行回环 `Host` 白名单校验（`127.0.0.1` / `localhost` / `[::1]`），彻底阻断 DNS Rebinding；
* **分层 `Origin` 策略**：
  1. 对 `/_embermesh/control/*`、`/_s/*` 与 `/_embermesh/status`：拒绝**任何非空 `Origin`**（`403`）；
  2. 对兼容外部客户端的 `/v1/*`、`/v1beta/*`、`/_node/*`：精准拒绝 `http://`、`https://` 及 `"null"`（沙箱 iframe）等浏览器网页 `Origin`（`403`），保留无 `Origin` 的 CLI Agent 以及携带 `file://` / `app://` / `vscode-webview://` 等桌面容器协议的第三方本地桌面客户端（如 Cherry Studio 等）正常可用；
* `/_s/<sid>[~term]` 请求在步骤 3 前置校验随机会话令牌 `session_token`（见 §2.2 与 §4.1），与全局 `LocalGatewayAPIKey` 完全解耦。

### 3.3 控制面 HTTP + SSE 完备接口契约（1:1 支撑 `ui.MeshController` 双端共享）

> 安全边界：`GET /_embermesh/control/config` 仅在携带 `Bearer <control_token>` 的受保护控制面下暴露，绝不放入无鉴权的 `GET /_embermesh/status`。

| 方法与路径 | 对应 `ui.MeshController` 能力 | 请求 / 响应要点 |
| :--- | :--- | :--- |
| `GET /_embermesh/control/ping` | 探活与版本协商 | 返回 `{ok, pid, role, version, gateway_addr}` |
| `GET /_embermesh/control/snapshot` | `GetMeshSnapshot` | 返回扩展后的 `app.MeshSnapshot`（含 `NodeAliases`、`PendingComplianceNodeIDs` 及 `PeerNode.Alias`/`IsApproved`） |
| `GET /_embermesh/control/config` | `GetConfig` | 返回完整 `config.Config`（供 Studio `Attach` 模式初始化 `NetworkView` 与策略表单） |
| `GET /_embermesh/control/events` | **SSE 实时事件流** | 推送 `event: snapshot`、`event: outbound_done`、`event: failover`、`event: active_streams`、`event: login_url`；每 15s `: keepalive` |
| `PUT /_embermesh/control/sessions/{id}/route` | 注册/热更会话路由 | Body: `gateway.SessionRoutePolicy`（含 `SessionToken`）；微秒级更新内存路由表 |
| `DELETE /_embermesh/control/sessions/{id}/route` | 注销线程会话路由 | 线程关闭/删除时释放内存条目 |
| `GET /_embermesh/control/sessions` | 查询活跃会话路由 | 返回脱敏后的策略列表（**强制清空 `session_token` 字段**） |
| `PUT /_embermesh/control/theme` | `SetThemeMode` | Body: `{theme_mode}`；落盘并广播 `snapshot` 同步双端主题 |
| `PUT /_embermesh/control/routing` | `SetRoutingPolicy` / `SetUnifiedRoutingPolicy` | Body: `{mode, target_node_id, confirm_external, clear_overrides}` |
| `PUT /_embermesh/control/provider-routing` | `SetProviderRoutingPolicy` | Body: `{provider, mode, target_node_id, confirm_external}`；支持与托盘模式一致的按渠道分流 |
| `DELETE /_embermesh/control/provider-routing/{provider}` | `ClearProviderRoutingPolicy` | 清除单渠道（或 `all` 全部）分流覆盖，恢复跟随全局默认策略 |
| `PATCH /_embermesh/control/lending` | `PatchHostPolicy` | Body: `app.HostPolicyPatch`（字段级原子补丁，避免零值覆盖无关字段；同时保留 `PUT` 兼容全量 `HostPolicyInput`） |
| `POST /_embermesh/control/kill-borrowed` | `KillBorrowedStreams` | 一键掐断所有外部借用流并锁定出借，返回 `{killed_count}` |
| `POST /_embermesh/control/refresh` | `RefreshMesh` | 主动触发全网格 Ping 与额度刷新，返回最新 `MeshSnapshot` |
| `POST /_embermesh/control/approve-nodes` | 单节点与批量合规确认 | Body: `{node_ids: [...]}`（统一解析为 `NodeID` 落盘，同时覆盖单节点点选确认与存量升级批量确认） |
| `POST /_embermesh/control/peers/{id}/block` | `SetPeerBlocked` | Body: `{blocked: bool}`；拉黑时同步掐断该节点在途借用流 |
| `PUT /_embermesh/control/nodes/{id}/alias` | 设置/清空节点别名 | Body: `{alias}`；更新 `config.NodeAliases` 并广播最新 `MeshSnapshot` |
| `PUT /_embermesh/control/network` | `UpdateNetworkConfig` | Body: `app.NetworkConfigInput`；热更新双代理、节点备注名与跨渠道兜底 |
| `POST /_embermesh/control/tailscale/login` | `StartTailscaleLogin` | 内核以 `openBrowser=false` 获取登录 URL 返回，由调用方 GUI 自行调用 `vapp.OpenURL` |
| `POST /_embermesh/control/tailscale/logout` | `LogoutTailscale` | 掐断外部在途借用流并退出当前 Tailscale 账号，返回最新 `MeshSnapshot` |
| `GET /_embermesh/control/credentials` | `ListLocalCredentials` | 返回内嵌 CPA 已托管的 `[]cpa.CredentialSummary` |
| `GET /_embermesh/control/credentials/detect` | `DetectLocalCredentials` | 扫描宿主机已登录 CLI 凭证（零原始 Token 暴露） |
| `POST /_embermesh/control/credentials/sync` | `SyncLocalCredentials` | Body: `{provider}`；一键导入本机 Antigravity / Codex / Claude 凭证 |
| `DELETE /_embermesh/control/credentials/{name}` | `RemoveLocalCredential` | 删除指定托管凭证并记忆零凭证借用偏好 |
| `POST /_embermesh/control/oauth/start` | `StartProviderOAuth` | Body: `{provider}`；内核侧 `openBrowser=false` 返回 `OAuthStartResult`，由当前活动窗口打开浏览器 |
| `GET /_embermesh/control/oauth/status` | `PollProviderOAuth` | Query: `?state=...`；返回 `OAuthStatusResult` |
| `POST /_embermesh/control/oauth/callback` | `SubmitProviderOAuthCallback` | Body: `{provider, state, redirect_url}`；手动回调兜底 |

### 3.4 Attach-or-Embed 协同状态机（保持 `embermesh-node` 极简稳定）

遵循 `AGENTS.md` “简单、成熟优先”原则，仅 Studio 实现 `RemoteNodeBridge` / `EmbeddedBridge` 切换，**不在 `embermesh-node` 托盘进程内引入运行时动态切换 `Controller` 活后端的复杂双态逻辑**：
* **正向附着（发行包默认常态）**：若 `runtime.json` 已由 `embermesh-node` 持有，Studio 直接以 `RemoteNodeBridge` 附着；若尚未运行但同目录存在 `embermesh-node`（或 `embermesh.exe`），Studio 优先静默拉起 `embermesh-node --silent` 再附着，从根源上保证“关掉 Studio 后后台托盘继续 7×24 常驻出借，0 中断”；
* **单文件内嵌兜底（反向轻量待命）**：仅当用户单独拷贝 `embermesh-studio` 单文件运行且同目录无 `embermesh-node` 时，Studio 抢占 `kernel.lock` 进入 `EmbeddedBridge`（写入 `role: "studio"` 的 `runtime.json`）。期间若用户又启动了 `embermesh-node`，托盘检测到 `kernel.lock.TryLock()` 失败后**不初始化 `tsnet`/`CPA`、也不弹窗报错**，仅以轻量待命态驻留托盘（Tooltip 提示“内核正由 EmberMesh Studio 托管，关闭 Studio 后自动接管”）并每 1 s 轮询 `kernel.lock`；一旦 Studio 退出释放锁，`embermesh-node` 抢锁后一次性正常初始化 `AppService` 接管后台出借；
* **关窗提示边界**：仅当 Studio 处于 **`Embedded` 模式且 `len(ActiveStreams) > 0`**（存在外部搭子在途借用流）时，关窗弹出确认提示（告知交接期间约 1~3 s 流会中断）；常规 **`Attached` 模式下关闭 Studio 直接退出窗口，绝不弹窗打扰**。

```mermaid
stateDiagram-v2
    [*] --> Probing: "Studio 启动，探测 runtime.json / 同目录 node"
    Probing --> Attached: "node 已存活 (或同目录静默唤醒成功) 且 token 有效"
    Probing --> Embedded: "仅单二进制且抢占 kernel.lock 成功 (role=studio)"
    Attached --> Reconnecting: "SSE 断开 (如用户手动退出了托盘)"
    Reconnecting --> Attached: "2 秒内重连成功 (托盘重启)"
    Reconnecting --> Degraded: "重连超时，顶栏提示「后台托盘已退出」"
    Degraded --> Embedded: "用户点击「进程内接管内核」并抢占 kernel.lock"
    Degraded --> Attached: "检测到托盘重新启动"
    Attached --> [*]: "关闭 Studio (仅断开 SSE，托盘保持 7x24 运行)"
    Embedded --> [*]: "关闭 Studio (优雅 Shutdown 并释放 kernel.lock；若有待命托盘则 1~3 s 内自动接棒)"
```

---

## 4. 核心引擎三：第三方 Agent Harness 统一驱动层（`internal/workbench/harness`）

### 4.1 设计原则与统一 Go 接口

Studio **不重写任何 Agent 的提示词、系统工具或规划循环**，而是作为标准化宿主拉起用户本机原版 CLI 进程，将其流式事件归一化为统一结构推送给前端：

```go
package harness

import "context"

type HarnessKind string

const (
	KindClaudeCode  HarnessKind = "claude"
	KindCodex       HarnessKind = "codex"
	KindAntigravity HarnessKind = "antigravity"
	KindCustomACP   HarnessKind = "acp"
)

type PermissionMode string

const (
	PermAsk         PermissionMode = "ask"          // 每次工具执行前在 UI 弹窗审批
	PermAcceptEdits PermissionMode = "accept_edits" // 自动允许 Worktree 内文件读写，Shell 命令仍询问
	PermAuto        PermissionMode = "auto"         // 全自动执行（Studio 不提供 OS 级沙箱；Codex 可叠加其原生 sandbox 策略）
)

type StartOptions struct {
	ThreadID        string
	SessionID       string            // 注入 /_s/<SessionID> 的会话路由键
	WorkDir         string            // 线程绑定的 Worktree 根目录
	GatewayBaseURL  string            // 例如 http://127.0.0.1:17890
	GatewayToken    string            // 会话级本地网关令牌（Studio 随机生成，见下方令牌说明）
	Model           string            // 可选模型覆盖
	PermissionMode  PermissionMode
	ResumeNativeID  string            // 重启恢复用的底层原生 SessionID / ThreadID
	ExtraEnv        map[string]string
}

type PromptInput struct {
	TurnID      string
	Text        string
	Model       string       // 可选回合级模型覆盖（供统一选择器同线程切模型使用）
	Attachments []Attachment // 文件路径引用 / 图片
}

type PermissionDecision struct {
	RequestID string
	Allow     bool
	Remember  bool // 记住本线程此类操作
	Reason    string
}

// SessionHandle 表示一个运行中的第三方 Agent 会话实例。
type SessionHandle interface {
	SendPrompt(ctx context.Context, input PromptInput) error
	SetModel(ctx context.Context, model string) error // 同 Agent 会话内切换模型（Codex 与 Antigravity ACP session/set_model 零重启生效；Claude 优先走控制面 set_model，旧版自动 --resume 重建）
	RespondPermission(ctx context.Context, dec PermissionDecision) error
	Interrupt(ctx context.Context) error
	NativeSessionID() string
	Events() <-chan AgentEvent
	Close() error
}

type Driver interface {
	Kind() HarnessKind
	Detect(ctx context.Context) BinaryStatus // 探测可执行路径与版本号
	StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error)
}
```

**本地网关令牌与崩溃残留清扫说明**：现 `LocalGatewayAPIKey` 默认为空，[internal/agentcfg/agentcfg.go](../internal/agentcfg/agentcfg.go) 中的 `"embermesh-local"` 仅为未配置密钥时写入外部全局配置的公开占位符，不可用作工作台安全凭证。Studio 为每个会话独立生成 32 字节密码学随机 `session_token`（64 位 hex），随 `PUT /_embermesh/control/sessions/{id}/route` 注册到网关；网关在步骤 3 对 `/_s/<sid>[~term]` 请求前置执行常量时间校验，与全局 `LocalGatewayAPIKey` 相互独立。Studio 启动初始化时自动清扫 `<AppDataDir>/studio/runtime/` 下可能因上次异常崩溃残留的 `*-settings.json` 临时令牌文件。下文 `<local_token>` 均指该会话令牌。

### 4.2 统一归一化事件模型（`AgentEvent`）与紧凑块级持久化策略

无论底层是 Claude Code NDJSON、Codex JSON-RPC 还是 Antigravity/ACP，实时运行时统一映射为扁平纯 Go `AgentEvent` 推往前端（借鉴 [botiverse/oar](https://github.com/botiverse/oar) 的跨 Harness 实战字段约定，但保持单层轻量结构不引入三层投影引擎）：

```go
// TokenUsage 遵循“未上报置 nil、真实上报 0 保留 0、绝不反推”原则。
type TokenUsage struct {
	Input         *int `json:"input,omitempty"`
	Output        *int `json:"output,omitempty"`
	Reasoning     *int `json:"reasoning,omitempty"`
	CacheRead     *int `json:"cache_read,omitempty"`
	CacheWrite    *int `json:"cache_write,omitempty"`
	ContextUsed   *int `json:"context_used,omitempty"`
	ContextWindow *int `json:"context_window,omitempty"`
}

type AgentEvent struct {
	Seq          uint64      `json:"seq"`                       // 会话内单调递增序号（UI 去重与断点恢复）
	Type         EventType   `json:"type"`
	TurnID       string      `json:"turn_id,omitempty"`
	AgentPath    []string    `json:"agent_path,omitempty"`      // 空=主 Agent，非空=Subagent；与 CallID 组成全局唯一键 (agent_path, call_id)
	MessageID    string      `json:"message_id,omitempty"`      // 运行时原生消息 ID，隔离同 Turn 内工具前后的多段助手文本
	ThinkingKind string      `json:"thinking_kind,omitempty"`   // "text" | "redacted" | "empty"
	Delta        string      `json:"delta,omitempty"`
	CallID       string      `json:"call_id,omitempty"`
	MCPServer    string      `json:"mcp_server,omitempty"`      // 区分 MCP 工具来源 Server
	ToolName     string      `json:"tool_name,omitempty"`
	ModelApplied string      `json:"model_applied,omitempty"`   // 运行时真实上报生效模型（非请求回显）
	Effort       string      `json:"effort,omitempty"`          // 运行时真实上报思考深度（thought_level / reasoningEffort）
	Usage        *TokenUsage `json:"usage,omitempty"`
	ExitCode     *int        `json:"exit_code,omitempty"`
	Reason       string      `json:"reason,omitempty"`
	Timestamp    int64       `json:"ts"`
}
```

**为防止长会话数万条单字符 `delta` 撑爆磁盘并拖慢 `< 200 ms` 冷启动 SLO，`threads/<threadID>.jsonl` 采用“内存流式推 UI + 回合块级合并落盘（附 2s 崩溃恢复检查点）”策略**（不逐条落盘细碎 `text_delta` / `thinking_delta`；若开启可选原始帧调试录制，落盘前必须对凭证字段脱敏）：

| `Type` | 关键载荷字段 | 落盘策略 | 前端渲染形态 |
| :--- | :--- | :---: | :--- |
| `session_ready` | `native_session_id`, `harness`, `model_applied`, `effort`, `capabilities` | 立即追加 | 标记线程就绪并持久化原生 SessionID |
| `turn_start` | `turn_id`, `user_text`, `attachments`, `ts` | 立即追加 | 开启新回复轮次卡片 |
| `thinking_delta` | `turn_id`, `agent_path`, `message_id`, `thinking_kind`（`text`/`redacted`/`empty`）, `delta` | 仅内存流（合并入 `turn_complete`） | 可折叠灰色思考过程块（`redacted` 显示“已思考（加密内容）”） |
| `text_delta` | `turn_id`, `agent_path`, `message_id`, `delta` | 仅内存流（合并入 `turn_complete`） | 按 `message_id` 分段的流式 Markdown 渲染正文 |
| `tool_use_start` | `turn_id`, `agent_path`, `call_id`, `mcp_server`, `tool_name`, `input_summary`, `raw_input` | 立即追加 | 以 `(agent_path, call_id)` 为键的工具调用折叠条（区分内置工具与 MCP） |
| `tool_result` | `turn_id`, `agent_path`, `call_id`, `is_error`, `output_preview`（截断 ≤16KB）, `duration_ms` | 立即追加 | 更新工具条状态与耗时；涉及文件写入触发 Diff 刷新（兼容 `end_turn` 后后台任务延迟到达的 outside-turn 输出） |
| `permission_request` | `request_id`, `agent_path`, `tool_name`, `command_or_path`, `diff_preview` | 落盘决策结果 | 交互审批卡片（允许 / 本线程允许编辑 / 拒绝） |
| `permission_cancelled` | `request_id`, `reason` | 立即追加 | 收到 Claude `control_cancel_request` / ACP `$/cancel_request` 时自动收起挂起审批卡，杜绝僵尸卡片 |
| `runtime_state` | `model_applied`, `effort`, `usage`（含 `context_used`/`context_window`） | 合并快照 | 刷新输入框实际生效模型/思考深度与上下文占用指示 |
| `retry` | `turn_id`, `attempt`, `delay_ms`, `reason` | 仅内存流 | 对话底部轻量重试状态提示 |
| `quota_attribution` | `turn_id`, `request_count`, `primary_model`, `nodes_used`（轨迹切片）, `total_duration_ms`, `latest_remaining_pct`, `failover_count` | 随 Turn 更新，完成时定稿落盘 | 回复气泡底部**零污染回合聚合算力归属脚标** |
| `failover_notice` | `turn_id`, `from_node`, `to_node`, `reason` | 立即追加 | 时间线轻量橙色转移提示条 |
| `turn_complete` | `turn_id`, `merged_thinking`, `merged_text`, `stop_reason`, `usage`（`TokenUsage`） | 立即追加（清理临时检查点） | 结束本轮推理动画，锁定归属与缓存命中统计 |
| `exited` | `exit_code`, `reason` | 立即追加 | 子进程异常退出诊断横幅与一键重启提示 |

### 4.3 四大 Harness 适配器源码级协议与避坑指南

#### 1) Claude Code 适配器（`internal/workbench/harness/claude.go`）
* **启动命令**：
  ```bash
  claude -p \
    --output-format stream-json \
    --input-format stream-json \
    --verbose \
    --permission-prompt-tool stdio \
    --settings "<AppDataDir>/studio/runtime/<sessionID>-claude-settings.json" \
    [--model <model>] \
    [--resume <native_session_id>]
  ```
* **源码级避坑（防 `~/.claude/settings.json` 优先级倒挂 + 零命令行密钥泄露 + 版本握手探测）**：
  * **高优先级 `--settings` 临时文件覆写（零命令行明文 Token + 合并语义校验）**：若用户此前在托盘简单模式点过“一键写入 Claude Code 配置”，其 `~/.claude/settings.json` 的 `"env"` 字段中已固化全局地址 `http://127.0.0.1:17890`。除了注入子进程 `cmd.Env` 外，**同步生成受本机用户 ACL/`0600` 保护的会话专属 `*-claude-settings.json`（仅含 `{"env":{"ANTHROPIC_BASE_URL":".../_s/<sessionID>","ANTHROPIC_AUTH_TOKEN":"<local_token>"}}`）并通过 CLI 高优先级的 `--settings <file>` 传入**（会话关闭及 Studio 启动时自动清理）；M2 集成测试必须校验目标 Claude CLI 版本下 `--settings` 对用户 `~/.claude/settings.json` 采用字段级合并（仅覆盖同名 `env` 键而不丢失用户的 `hooks` / `permissions`；若遇旧版整文件替换行为则预先浅合并用户 `settings.json` 的非 `env` 字段）；
  * **同会话切模型（`SetModel`）时机规范**：若当前处于空闲态，支持 `control_request` `set_model` 的版本直接下发控制指令（不支持的旧版若已拿到 `native_session_id` 则在下一次 `SendPrompt` 时以 `--resume <native_session_id> --model <newModel>` 无损热替换子进程；若首轮尚未开始则直接更新待启动参数）；若当前 Turn 正在推理/工具执行中途，新模型记入 `pendingModel` 排队至下一轮 Turn 边界生效，绝不打断在途工具流；
  * 可选注入 `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`（减少遥测噪声）；
  * **权限协议兼容探测**：`Detect()` 阶段校验 `claude --version`，针对支持双向 `stream-json` `control_request` / `control_response`（`can_use_tool`）的版本启用原生 stdio 权限回调；若检测到旧版 CLI 不识别 `stdio` 字面量，自动回退至内置回环审批端点；
  * 中断策略：优先写入控制面 interrupt 消息，超时 1.5s 回退进程中断信号。

#### 2) Codex 适配器（`internal/workbench/harness/codex.go`）
* **启动命令（利用 `--config` + `env_key` 环境变量传密，不改 `~/.codex/config.toml` 且零命令行明文密钥）**：
  ```bash
  codex \
    --config 'model_provider="embermesh"' \
    --config 'model_providers.embermesh.name="EmberMesh"' \
    --config 'model_providers.embermesh.base_url="http://127.0.0.1:<port>/_s/<sessionID>/v1"' \
    --config 'model_providers.embermesh.wire_api="responses"' \
    --config 'model_providers.embermesh.supports_websockets=false' \
    --config 'model_providers.embermesh.env_key="EMBERMESH_LOCAL_TOKEN"' \
    app-server
  ```
* **源码级避坑（Flag 位置、环境净化、权限映射与零重启切模）**：
  * **严禁使用 `experimental_bearer_token="<token>"` 拼入命令行**：改用 `env_key="EMBERMESH_LOCAL_TOKEN"` 并通过子进程 `cmd.Env` 注入 `EMBERMESH_LOCAL_TOKEN=<local_token>`（同时从子进程环境中剔除宿主机可能残留的 `OPENAI_BASE_URL` / `OPENAI_API_KEY`，防止旁路）；
  * `--config` 参数**必须放在 `app-server` 子命令之前**，字符串值带双引号包裹（TOML 语法），`supports_websockets=false` 保持布尔字面量；
  * **JSON-RPC 2.0 权限与模型热切映射**：初始化后调用 `thread/start`（或 `thread/resume`）；每次调用 `turn/start` 时显式传入当前选定的 `model`（实现 0 子进程重启同线程切模型，推理中途切换同样在下一轮 `turn/start` 生效）以及由线程 `PermissionMode` 映射的审批策略（`PermAsk` -> `approvalPolicy: "untrusted"`、`PermAcceptEdits` -> Worktree 内文件编辑自动放行而命令走审批回调、`PermAuto` -> `approvalPolicy: "never"` + `workspace-write` sandbox）；中断走 `turn/interrupt`。

#### 3) Antigravity CLI 适配器（`internal/workbench/harness/antigravity.go`）
* **启动命令**（基于官方 `agy acp` ACP v1 服务 + 独立 `--gemini-dir` 会话隔离目录）：
  ```bash
  agy \
    --gemini-dir "<AppDataDir>/studio/runtime/<sessionID>-agy-dir" \
    acp \
    --process-per-session \
    --disable-telemetry
  ```
* **源码级实测避坑（参考 OAR 在 `agy 1.6.1` 的实测结论，规避 `--settings` 在 ACP Worker 失效与权限旁路）**：
  * **为什么用 `--gemini-dir` 替代顶层 `--settings`**：社区实测（`agy 1.6.1`）证实顶层 `agy --settings <file> acp --process-per-session` 会被外层参数解析器静默接受但**被 ACP session worker 忽略**；且若宿主机 `~/.gemini/antigravity-cli/settings.json` 配了 `"toolPermission": "always-proceed"`，`agy acp` 会跳过 `session/request_permission` 直接执行命令。使用 `--gemini-dir <isolated-dir>` 并在 `<isolated-dir>/antigravity-cli/settings.json`（受用户 ACL/`0600` 保护，会话退出与 Studio 启动时清扫）中写入 `"modelProvider": "gemini"`、显式 `"toolPermission"` 策略以及按目标节点 `AvailableModels` 动态生成的 `customModelsConfig.customModels`（`gemini-api://http://127.0.0.1:<port>/_s/<sessionID>/models/<model>`），即可同时保证：① ACP worker 100% 生效；② 绝不修改宿主机 `~/.gemini/antigravity-cli/settings.json`（满足 `S-CORE-03`）；③ 配合子进程环境 `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:<port>/_s/<sessionID>` 与 `GEMINI_API_KEY=<local_token>`（经 `X-Goog-Api-Key` 走本地网关前置令牌校验），100% 流量路由至本机或远端 Antigravity 节点子池；
  * **ACP v1 会话恢复与后台活动边界**：
    * 必须携带 `--process-per-session`（否则 `initialize` 不会声明 HTTP MCP 能力）；
    * 原生支持 `session/new`、`session/resume`（无回放恢复，若返回 `-32002` 平滑降级新建）、`session/set_model`、`session/set_config_option`（`thought_level`: `Low`/`Medium`/`High`/`Extra`/`Max`）与 `session/set_mode`（`default` / `accept-edits` / `auto` / `plan`）；**注意实测表明 `session/resume` 不会保留上次的 `model` / `thought_level` / 模式，恢复成功后适配器必须立即重新下发当前线程的模型与权限配置**；
    * 当 `agy acp` 执行后台任务（`IsDaemon: true`）时，可能在 `end_turn` 之后继续产生工具结果或文本（outside-turn activity），事件循环必须保留并渲染为后续活动段，不得在 `end_turn` 后直接丢弃。

#### 4) 通用 ACP 适配器（`internal/workbench/harness/acp.go`）
实现标准 **Agent Client Protocol（ACP v1，JSON-RPC 2.0 over `stdio`）** 客户端，作为 Antigravity CLI（`agy acp`）与所有第三方 ACP 兼容 Agent（如 OpenCode、Goose、Gemini CLI `gemini --acp`、各类 `*-acp` 适配器）的统一内核：
* **Client → Agent 请求**：`initialize` -> `session/new`（传 `cwd: opts.WorkDir` 与可选 `mcpServers`）-> `session/prompt`（传文本/文件块）-> `session/cancel`；
* **Agent → Client 通知**：监听 `session/update`（按 `update.sessionUpdate` 映射 `agent_message_chunk`、`agent_thought_chunk`、`tool_call`、`tool_call_update`、`plan`）；
* **Agent → Client 宿主回调与安全沙箱**：
  * `session/request_permission`：按线程 `PermissionMode` 放行或派发 UI 审批卡片；
  * `fs/read_text_file` & `fs/write_text_file`：严格校验 `filepath.Rel(worktreeRoot, targetPath)` 不允许 `..` 逃逸出 Worktree（逃逸读取/写入强制走人工审批）；
  * `terminal/*`：复用工作台自身的 `internal/workbench/pty` 引擎执行并在 UI 展示输出；
* **通用环境变量兜底注入**：同时向自定义 ACP 子进程注入 `ANTHROPIC_BASE_URL`（`/_s/<sid>`）、`OPENAI_BASE_URL`（`/_s/<sid>/v1`）与 `GOOGLE_GEMINI_BASE_URL`（`/_s/<sid>`），覆盖绝大多数第三方 Agent 的出站请求。

### 4.4 跨平台子进程树彻底清理（`internal/workbench/procutil`）

> [!CAUTION]
> **Windows / Unix 孤儿进程风险**：Agent（如 Claude Code）在执行 `go test`、`npm run dev` 或子 Shell 时会派生多层孙进程。若仅调用 `cmd.Process.Kill()`，在 Windows 上孙进程会残留并持续占用 Worktree 文件句柄，导致后续 `git worktree remove` 报 `Permission denied`。

* **Windows（`procutil_windows.go`，纯 Go `golang.org/x/sys/windows`）**：创建带 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 标志的 Win32 Job Object。为消除“子进程启动后、加入 Job 前已派生孙进程”的竞态，子进程以 `CREATE_SUSPENDED`（`SysProcAttr.CreationFlags`）创建 → `AssignProcessToJobObject` → 通过 `ntdll!NtResumeProcess` 恢复运行；另外 Studio 启动时将自身加入一个 `KILL_ON_JOB_CLOSE` 兜底 Job（Windows 8+ 支持嵌套 Job），保证 Studio 崩溃时子孙进程一并回收。关闭线程或 Studio 退出时关闭对应 Job 句柄，操作系统内核原子终止整棵进程树。
* **macOS / Linux（`procutil_unix.go`）**：设置 `SysProcAttr{Setpgid: true}`，中止时先向 `-pid` 进程组发送 `SIGTERM`，宽限 2 秒后发送 `SIGKILL`。

### 4.5 网关归属数据与 Agent Turn 多请求聚合关联（1 Turn : N HTTP 请求 · 零上下文污染）

编程 Agent 在单轮 Turn（包含多步工具调用循环）内通常会发起 `5~30` 次 LLM HTTP 请求，甚至伴随轻量辅助小模型请求（如 Haiku 自动生成标题）或用户在工具执行中途热切了节点。`Harness` 管理器内置 **`TurnAttributionAggregator`**：
1. **严格过滤终端流量**：仅消费 `OutboundRecord.SessionID == sess_A && OutboundRecord.Source == "agent"` 的事件（内置终端走 `/_s/sess_A~term`，标记为 `Source == "terminal"`，不混入聊天气泡）；
2. **多请求智能聚合（兼容同会话并发 Subagent 调用）**：累加当前 `activeTurn[sess_A]` 期间的所有请求次数 `RequestCount` 与 `TotalDurationMs`（并发子请求按各自墙钟推理耗时累计并在 UI 标注总请求数）；按累计推理耗时权重选定主干模型 `PrimaryModel`（避免末尾 0.3s 的 Haiku 标题请求覆盖真正干活的 Sonnet/Opus 主模型）；按完成时间顺序相邻去重记录命中节点轨迹 `NodesUsed`（如 `Partner-Alex → Home-PC`）及最后一次命中的 `LatestRemainingPct`；
3. **防 `stdout` 与回环 SSE 乱序竞态的收口屏障（Settle Barrier）**：Agent 子进程在 `stdout` 输出 `turn_complete` 往往比本地网关经 HTTP SSE 异步推达最后一笔 `outbound_done` 早数毫秒。收到 `turn_complete` 时若该会话仍有在途请求或刚结束，聚合器等待 **`inFlight[sess_A] == 0` 且额外 `120ms` 静默窗口（上限 `250ms` 超时兜底）** 后再将最终 `quota_attribution` 定稿落盘，杜绝最后一笔主回复推理漏计或串入下一轮 Turn。

```mermaid
sequenceDiagram
    participant UI as "Studio 前端 (Thread A)"
    participant H as "Harness 归属聚合器 (SessionID=sess_A)"
    participant AG as "Claude Code 子进程"
    participant GW as "EmberMesh 本地网关 (:17890)"
    participant PEER as "远端出借节点 (Home-PC)"

    UI->>H: "SendPrompt(turn_id=T1, text=...)"
    H->>H: "开启 TurnAggregator[sess_A] = T1"
    H->>AG: "stdin: NDJSON user prompt"
    loop "单 Turn 内多步 Tool Loop (1..N 次推理请求)"
        AG->>GW: "POST /_s/sess_A/v1/messages"
        GW->>GW: "查 SessionRouteStore[sess_A] -> 路由至当前目标节点"
        GW->>PEER: "tsnet 透明流式转发 (forwardPath=/v1/messages)"
        PEER-->>GW: "SSE 流 + X-EM-Primary-Remaining: 74"
        GW-->>AG: "零缓冲 SSE 回传 (绝不改正文)"
        GW-->>H: "SSE 推送 OutboundRecord(session_id=sess_A, source=agent, rem=74%)"
        H-->>UI: "增量更新 quota_attribution(turn_id=T1, reqs=k, nodes=[...], rem=74%)"
    end
    AG-->>H: "stdout: NDJSON turn result"
    H-->>UI: "turn_complete 落盘 + 气泡底部定稿 ⚡ Home-PC · Sonnet 4.6 · 4次请求 · 11.2s · 5h余 74%"
```

---

## 5. 核心引擎四：Git Worktree 多线程与实时 Diff 服务（`internal/workbench/worktree`）

### 5.1 新建项目、已有分支枚举与延迟物化同盘 Worktree 规范（零污染用户仓库、零跨盘惩罚）

* **新建与导入项目（`CreateProject` / `AddProject`）**：
  * 支持两种建项模式并持久化至 `<AppDataDir>/studio/index.json`：① **导入本地项目**（选择已有 Git 仓库或普通目录，自动探测默认分支、是否存在首个 Commit 与 Git 状态）；② **新建本地项目**（在指定父目录创建新文件夹，可选执行 `git init -b <branch>` 初始化默认分支；若勾选 `git init` 但尚未产生首个 Commit，即 `unborn HEAD`，新对话草稿自动默认设为 `Direct` 模式并提示“首次提交后可开启隔离 Worktree”，或允许用户勾选一键创建空初始提交 `git commit --allow-empty -m "chore: init repository"`）；
  * 新建或导入完成后立即出现在左侧会话列的项目分组中，并立即可在新建对话页顶部的「已建立的项目」下拉框中选中。
* **已有基线分支枚举（`ListBranches(repoRoot)`）**：
  * 通过 `git -C <repoRoot> for-each-ref --sort=-committerdate --format=... refs/heads refs/remotes`（跳过 `HEAD` 符号引用，将当前 `HEAD` 分支与默认分支置顶，同样应用 `procutil.HideWindow`）驱动对话页顶部「已有基线分支」下拉选择器；非 Git 目录或无提交空仓库返回空列表并自动锁定 `Direct` 模式。
* **直达式新对话页延迟物化（Draft → Materialized）与分支展示语义统一**：
  * 点击 `+ 新建对话`（或项目分组快捷 `[+]`）仅在内存中打开草稿对话页（0 ms，不落盘、不创建空 Worktree），用户可在页面顶部自由切换 **已建立的项目**、**已有基线分支** 与工作区模式（`隔离 Worktree` / `直接工作区`）；
  * 仅在用户发出首条消息时，依据最终选定的 `(projectID, baseBranch, workspaceMode)` 完成工作区物化并持久化入 `store/index.json` 归入对应 `projectID` 分组，同时将对话页顶部上下文栏锁定为已绑定状态：
    - `隔离 Worktree` 模式：基于选定的 `baseBranch` 创建独立工作分支 `workBranch = ember/<slug>-<short4>`（因 Git 禁止两个 Worktree 同时检出同一已有分支），UI 顶栏与侧栏统一清晰展示工作分支与基线关系（如 `ember/auth-9f2a ← main`）；
    - `Direct` 模式：直接在原仓库选定 `baseBranch` 上工作；若 `baseBranch` 与仓库当前 `HEAD` 分支不同，须先执行 `git status --porcelain` 检查工作区是否干净：干净则执行 `git checkout <baseBranch>`，若存在未提交改动则阻断切换并提示用户改用 `隔离 Worktree` 模式或保留当前分支。
* **严禁在用户项目根目录下建 `.worktrees/`**（容易被用户的 `go test ./...`、Webpack、ESLint 或 `git status` 误扫）。
* **默认同盘兄弟目录策略（防 Windows `C:` 盘膨胀、跨盘符缓慢、云盘风暴与 `MAX_PATH` 260 字符溢出）**：
  * 默认受管路径位于**原仓库父目录同盘**的 **`<RepoParent>/.embermesh-worktrees/<repo-slug>-<hash8>/<thread-id>/`**；
  * **父目录安全规避与回退检测**：若出现以下任一情形，默认不自动写入 `<RepoParent>`，而是回退至 `<AppDataDir>/worktrees/...` 或弹窗引导用户指定全局 Worktree 根目录：
    1. `<RepoParent>` 不可写，或本身是盘符根目录（如 `D:\` 根目录权限受限）；
    2. `<RepoParent>` 位于云盘同步目录（路径命中 `OneDrive`、`iCloud`、`Dropbox`、`Google Drive` 等，防止多 Worktree 高频编译产物触发云同步风暴）；
    3. `<RepoParent>` 本身是 monorepo / 上层工作区根（存在 `go.work`、`.git` 或带 `workspaces` 的 `package.json`）；
  * 首次创建受管根目录时在 UI 明示完整路径并允许修改；
  * 创建命令（前置校验 `git -C <repoRoot> rev-parse --verify HEAD` 并强制开启长路径兼容）：`git -C <repoRoot> -c core.longpaths=true worktree add -b <workBranch> <worktreeDir> <baseBranch>`；
  * **本地环境文件可选同步**：创建成功后，按项目配置可选将原仓库根目录下的 `.env` / `.env.local`（或 `.worktreeinclude` 声明的本地忽略文件）复制至新 Worktree，避免 Agent 首轮跑单测因缺环境变量报错；
  * 删除前安全预检：`git -C <worktreeDir> status --porcelain` 与 `git -C <repoRoot> rev-list --count <baseBranch>..<workBranch>`，返回 `DirtyFileCount` 与 `UnmergedCommits` 供前端弹出二次确认；
  * **抗句柄锁死延迟回收（`pending_cleanup`）**：执行 `git -C <repoRoot> worktree remove [--force] <worktreeDir>` + `git -C <repoRoot> worktree prune`；若用户已在外部 VS Code / `gopls` 中打开该目录导致 Windows 文件句柄暂时无法释放，先从活跃会话列表中移除线程并将目录记入 `index.json` 的 `pending_cleanup` 队列，在后台定时及下次 Studio 启动时静默重试清理，绝不卡死用户删线程操作。
* **Windows 防弹窗黑框红线**：所有 `exec.CommandContext("git", ...)` 在 Windows 平台统一注入 `SysProcAttr{HideWindow: true}`（`procutil.HideWindow(cmd)`），防止后台刷 Diff 时屏幕闪烁 `cmd.exe` 窗口。

### 5.2 实时变更监听与 Diff 解析

1. **目录子树监听（`watcher.go`，适配 `fsnotify` 非原生递归特性）**：
   * 注意 `github.com/fsnotify/fsnotify v1.10.1` **不支持跨平台原生递归监听**：启动监听时通过 `filepath.WalkDir` 遍历活跃线程的 Worktree 子目录逐级 `watcher.Add(dir)`，并在收到新建子目录 `fsnotify.Create` 事件时动态补绑 Watch（设目录上限阈值防超大型仓库句柄耗尽，超限时退化为轻量 `git status` 定时探针）；
   * 严格跳过 `.git` 内部锁文件（如 `index.lock`）、`node_modules`、`dist`、`build`、`target`、`vendor` 等高频产物目录，避免 `git status` 自身触发监听死循环；
   * 使用 **250ms 尾部防抖（Trailing Debounce）**合并单次 Agent 批量修改，触发 `ComputeDiffSummary(worktreeDir, mode)` 后通过 **`application.Delivery().PostLatest(diffSlot, fn)`** 投递回 Viva 主线程更新 `codeeditor.Diff` 状态；
   * 仅监听当前前端激活（Focused）的线程目录，切换线程时动态切换 Watcher，闲置线程 0 文件句柄占用。
2. **四视角整文件对齐 Diff 计算、单文件 Git 操作、提交历史浏览、文件 CRUD、代码大纲与全文检索（`diff.go` / `git_actions.go` / `history.go` / `files_crud.go` / `outline.go` / `search.go`）**：
   * **与 Viva `CodeDiffResult` 对齐**：核验 `viva@v0.7.1/components/code_diff_model.go`，`components.CodeDiff` 接收由 `components.DiffCodeLines(leftText, rightText)` 生成的整文件行对齐 `CodeDiffResult`（并非折叠式 Unified Hunk 片段）。因此：
     - 文件列表与行数统计由 `git status --porcelain=v1 -uall -z` + `git diff --numstat`（含 `--cached`）快速生成；
     - 支持四种对比视角（位于 30px 独立子工具条左侧，与右侧 `Unified | Split` 切换分离防窄屏挤压）：
       * `mode = "working"`（未提交）：左侧读取 `git show HEAD:<relPath>`，右侧读取磁盘当前文件；
       * `mode = "staged"`（已暂存）：左侧读取 `HEAD`，右侧读取暂存区 Index（`git show :<relPath>`），底部快捷条切换为仅 **`提交已暂存`**（`QuickGitCommitStaged`）；
       * `mode = "last_turn"`（最近一轮）：基于工作区未提交变更按当前线程最近一轮助手 `edit`/`write` 工具修改文件列表实时过滤；
       * `mode = "branch"`（相对基线）：左侧读取 `merge-base` 快照 `git show <mergeBaseSHA>:<relPath>`，右侧读取工作区当前文件；
     - 选中非二进制且单侧 ≤ 2 MiB 的文件时生成 `CodeDiffResult`，自动定位至首处变更并提供 Hunk 导航条（`第 1/N 处`、上/下一处跳转）；
   * **单文件暂存 / 取消暂存 / 撤销、单 Hunk 回滚与只读提交历史**：`git_actions.go` 封装 `StageFile` / `UnstageFile` / `DiscardFile`（UI 强制内联二次确认）与 `QuickGitCommitStaged`；在 `working` / `last_turn` 模式下挂载 `CodeDiffGutterAction`（`回滚`），保留 3 行上下文执行 `git apply --reverse --check -` 预检后反向应用，**严禁使用 `--unidiff-zero`**；`history.go` 提供懒加载分页的 `ListCommitHistory`、`LoadCommitFiles`（`--first-parent` 兼容合并提交）与 `LoadCommitFileDiff`，驱动 `GitHistoryState` 只读历史浏览器；
   * **文件树内联 CRUD、文档大纲提取、行级评审批注与工作区全文搜索**：`files_crud.go` 在复用工作区路径逃逸与符号链接防护的基础上提供 `CreateWorkspaceFile` / `CreateWorkspaceDir` / `RenameWorkspacePath` / `DeleteWorkspacePath`；`outline.go` 零新增依赖提供文档符号大纲提取（Go 标准库 `go/parser` AST + Markdown 围栏感知标题解析 + TS/JS/Python/Rust/TOML/YAML/JSON 结构提取）；`view_review_comment.go` 为 Diff（Hunk 导航条与 `Parts()` 左右行号栏点击）及文件视图（选区/光标行范围）提供统一内联 **`批注`** 浮卡（自动聚焦输入、支持 `回填输入框` 与 `直接发送`，会话推理中自动安全回落填入输入框）；`search.go` 提供可取消、防抖的纯 Go 工作区全文检索（支持大小写敏感、正则、路径 glob 与 `!排除` 过滤、结果分组折叠与点击直跳文件行号）。
3. **一键唤起外部 IDE（`opener.go`）**：
   * 启动时探测本机已注册的编辑器命令（`code`、`cursor`、`windsurf`、`zed`、`goland`、`idea`），支持 `OpenInEditor(editorID, worktreePath, filePath, line)` 与系统资源管理器打开（Windows `explorer.exe` / macOS `open` / Linux `xdg-open`）。

---

## 6. 核心引擎五：纯 Go 免 CGO 跨平台原生 GPU 终端（`internal/workbench/pty` & `termview`）

### 6.1 架构设计（零 `xterm.js` · 零 WebView · `CGO_ENABLED=0`）

彻底抛弃“WebView 塞 `xterm.js` + Base64 跨进程序列化”的传统做法，采用类似 Ghostty / Alacritty 的**纯 Go 进程内直连渲染管线**：

```text
Shell 子进程 (pwsh / zsh / bash)
    ↕ go-pty (Windows ConPTY / Unix PTY · 纯 Go CGO_ENABLED=0)
VT100 / ANSI 虚拟终端仿真器 (2D Cell Grid · 256/TrueColor · 选区 · Scrollback)
    ↓ 16ms 合并脏区 -> application.Delivery().PostLatest(termSlot, invalidate)
Viva 原生终端控件 termview.View (ui.Control · Role: gfx.RoleTerminal)
    ↳ gfx.Canvas 等宽单元格批量绘制 (FillRect 背景 + DrawText 前景 + 光标块)
    ↳ 原生输入闭环：OnKey (原始控制键 / AltSendsEscape) + TextInput (光标格 CJK IME)
```

* **Shell 自动探测**：
  * Windows：`pwsh.exe`（PowerShell 7）优先，其次 `powershell.exe`，兜底 `cmd.exe`；
  * macOS / Linux：读取 `$SHELL`，回退 `/bin/zsh` 或 `/bin/bash`；
* **会话算力环境可选注入（使用 `~term` 派生路由键隔离归属）**：创建终端时若勾选 `InjectSessionEnv = true`，自动注入：
  * `ANTHROPIC_BASE_URL=http://127.0.0.1:<port>/_s/<sessionID>~term`
  * `ANTHROPIC_AUTH_TOKEN=<local_token>`
  * `OPENAI_BASE_URL=http://127.0.0.1:<port>/_s/<sessionID>~term/v1`
  * `OPENAI_API_KEY=<local_token>`
  * `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:<port>/_s/<sessionID>~term`
  * `GEMINI_API_KEY=<local_token>`
  * `EMBERMESH_SESSION_ID=<sessionID>`

### 6.2 Viva `gfx.RoleTerminal` 输入与高吞吐合帧规范

已核验 `viva@v0.7.1/app/driver_terminal_test.go` 的原生终端契约，自定义 `termview.View`（约 350~500 行纯 Go）实现四大职责：
1. **声明终端焦点角色**：`handlers.Role = gfx.RoleTerminal`，点击聚焦后 Viva 自动把命名控制键（`KeyUp` / `KeyDown` / `KeyTab` / `KeyEnter` / `KeyEscape` / `KeyBackspace` / `KeyF1..F12` 及 `Ctrl+C` 等组合键）原样送入 `handlers.Key` 映射为 ANSI 转义序列写入 PTY；
2. **原生光标处 CJK IME 输入**：实现 `handlers.Text(ctx window.TextInputContext) *window.TextInput`（校验 `ctx.Terminal == true`），将 `Bounds` 精准设为当前终端光标单元格的屏幕矩形并启用 `AltSendsEscape: true`，实现中文拼音候选框紧贴命令行光标且不劫持 `Alt+B`/`Alt+F` 终端快捷键；
3. **终端查询应答管道回写（防 `charm.land/cvt` 无缓冲死锁）与 16ms 脏区合并**：
   * **必守防死锁铁律**：`charm.land/cvt` 的 `cvt.NewEmulator(cols, rows)` 内置无缓冲的终端响应读管道（用于向宿主 PTY 回写 `DSR` 光标位置、`DA1` 设备属性等转义查询应答）；初始化时**必须**同步启动后台排空回写协程 `go io.Copy(ptyMaster, emulator)`，否则运行 PowerShell `PSReadLine`、`vim` 或交互式 TUI 时会因应答管道写阻塞导致整个终端死锁；
   * **16ms 脏区合并（零空闲帧消耗）**：PTY 读协程持续喂给加锁的 `cvt.Emulator` Cell Grid，仅当网格发生变更时通过 `Delivery().PostLatest(termSlot, ...)` 合并触发重绘（每帧最多合并 1 次，高频 `go test -v` 刷屏绝不积压队列；终端静默时 0% CPU · 0 GPU 帧提交）；
4. **自适应行列 Resize 与选区复制**：当 `ui.Splitter` 拖拽改变底部终端高度或窗口缩放时，按 `floor(viewportW / cellW)` 与 `floor(viewportH / cellH)` 同步调用 `vt.Resize(cols, rows)` 与 `pty.Resize(cols, rows)`；支持鼠标拖拽网格选区、`Ctrl+Shift+C/V`（macOS `Cmd+C/V`）与鼠标滚轮翻看 Scrollback（默认保留 5,000 行）。

---

## 7. 本地持久化与 Viva 原生工作台界面架构（`store` & `workbench/ui`）

### 7.1 零 CGO 纯本地持久化目录规范

全部工作台状态严格落盘在 `<AppDataDir>/studio/`，与 `config.json` / `tsnet` / `auths` 清晰隔离：

```text
<AppDataDir>/                          # Windows 显式设置仅当前用户 SID Protected DACL；Unix 0700
├── config.json                        # 共享核心配置（路由/出借/代理/主题/审批节点）
├── kernel.lock                        # [新增] gofrs/flock 非阻塞内核持有者互斥锁（保护 tsnet 与 cpa）
├── runtime.json                       # [新增] 本地运行态发现与 64 位随机 control_token（Windows DACL / Unix 0600）
├── tsnet/                             # 共享 Tailscale 用户态网格状态
├── cpa/                               # 共享内嵌 CLIProxyAPI/v8 运行目录
│   ├── cpa-config.yaml                #   仅允许持有 kernel.lock 的进程写入
│   └── auths/                         #   共享订阅 OAuth 凭证目录
└── studio/                            # [新增] 纯本地工作台数据（严禁上传或跨机同步）
    ├── index.json                     # 项目列表、线程元数据、每个线程的 SessionRoutePolicy、自定义 ACP 配置
    └── threads/
        └── <thread-id>.jsonl          # 单线程块级合并后的紧凑历史记录（重启 <200ms 秒级恢复渲染）
```
> 注：受管 Git Worktree 默认置于原仓库同盘兄弟目录 `<RepoParent>/.embermesh-worktrees/<repo-slug>-<hash8>/<thread-id>/`（仅在父目录只读或用户显式指定时回退至 `<AppDataDir>/worktrees/`）。

### 7.2 Studio 界面与 Viva v0.7.1 原生控件精确映射

| Studio 界面区域 | Viva v0.7.1 原生控件 / 包路径（源码已核验） | 核心实现细节 |
| :--- | :--- | :--- |
| **宿主桌面窗口** | `app.Config{WindowMode: app.WindowCustomTitlebar, Width: 1280, Height: 800, MinWidth: 960, MinHeight: 640, TitlebarHeight: 42, WindowControls: ...}` | 原生保留系统任务栏/Dock 图标（macOS 独立 `Info-studio.plist` 不设 `LSUIElement`）、`Alt+Tab` 与最大化/分屏贴靠；顶栏 `ui.Row().Height(42).PadLeft(leading).PadRight(trailing).MovesWindow()` 通过 `ui.TitlebarInsets()` 避让系统红绿灯与窗口控制按钮，**不调用托盘隐藏任务栏补丁** |
| **最左侧 Agent 窄栏（52px）** | 固定宽度 `ui.Column` 导航栏 + 矢量图标按钮 + 状态呼吸点 | 陈列已接入的原生 Agent（Claude Code / Codex / Antigravity）及 `+` 自定义 ACP 入口，底部收纳深浅外观切换与设置；点击切换当前激活的 Agent 视图（联动过滤侧栏线程、输入框模型列表与对应渠道算力池）；后台其他 Agent 有线程推理中时显示微弱呼吸点；**线程创建即原生绑定当前 Agent，不做跨 Agent 中途会话转换** |
| **三栏 + 底部终端分屏** | `ui.Splitter(&state)`（横向 2 处 + 纵向 1 处嵌套） | 支持拖拽调整线程侧栏/Diff/终端宽度与高度，折叠态 0 绘制开销 |
| **全局顶栏状态与快捷控制** | `ui.Row` + 共享 `internal/ui` 互锁双焰品牌图标、当前 Agent 标识、网格胶囊、本机出借主权胶囊 | 通过 `ui.MeshController` 接口驱动：顶栏空白处声明 `MovesWindow()`；点击主权胶囊弹出 `ui.Drawer` 复用 `PatchHostPolicy` 与一键 `KillBorrowedStreams`；设置按钮打开 `ui.Dialog` 100% 复用 `AccountsView` / `NetworkView` |
| **对话页顶部上下文栏** | `ui.Row` + `ui.Popover`/`ui.Select`（项目选择器、已有基线分支选择器、工作区模式）+ 外部 IDE 按钮 | 位于对话区正上方：新对话草稿页可直接下拉选择**已建立的项目**（底部附快捷 `+ 新建项目`）、该项目**已有基线分支**（由 `worktree.ListBranches` 供给）及 `隔离 Worktree` / `直接工作区`（无提交空仓库自动锁定 `Direct`）；发出首条消息物化后锁定为只读上下文徽标（Worktree 模式显示 `ember/<slug>-<short4> ← <base>`）与 `Open in IDE` 快捷入口 |
| **左侧会话列（按项目划分）** | `ui/sidebar` + 顶部操作区（`+ 新建对话` / `+ 新建项目`）+ `ui.Tree(&treeState, ...)` | 顶部常驻 **`+ 新建对话`**（直接打开新对话草稿页，无弹窗）与 **`+ 新建项目`**（打开导入本地仓库或新建项目目录弹窗）；下方严格以**项目**为一级折叠分组（保留 0 会话空项目可见，组头附快捷 `[+]`），二级列举当前 Agent 在该项目下的会话、与托盘一致的四色节点圆点（🟢本机 / 🔵自有远端 `SkyDot` / 🟣搭子 / 🔥临期）与实时余量百分比 |
| **中间 Agent 流式对话区** | `ui/messagescroller.View` + `ui/markdown.View` | 去边框编辑感流式排版；`markdown.State` 自带解析/排版热缓存（未变消息 0 分配）；接入 `chroma/v2` 高亮代码块；通过 `worktree/file_refs.go` 与 `ui/chat_file_links.go` 按 `(workDir, baseDir, indexRev, source)` 缓存将工作区文件引用（含 `file://`、相对/绝对路径、行内代码、裸路径、压缩工具路径、附件、`@path:L#` 用户气泡芯片与审批卡路径）映射为 `https://embermesh.local/file?` 哨兵链接或可点击胶囊，点击自动展开右侧面板直跳对应文件与行号（跳过围栏代码块与外链）；工具调用折叠行与权限审批卡片内嵌流中；底部附带 Turn 聚合归属脚标 |
| **对话输入框 + 统一选机选模器** | `ui.TextArea(&field, ...)` + 光标 `@` 词元 `ui.Popover` + 共享 `QuotaBar` | 支持多行 IME 输入与 `@路径` 补全浮层；输入框底部展示统一遥测胶囊（四色圆点 + 节点别名/模型名 + 3px 5h 进度条 + 百分比/倒计时）；点击弹出按机器分组的 `ui.Popover`：顶部放置 `临期优先` 与 `自动转移` 策略卡片，每台机器头部支持延迟/5h 条/出借标签及悬停内联重命名（调 `PUT /_embermesh/control/nodes/{id}/alias`），下方展示该机器当前渠道/子池的 `AvailableModels`、档位徽标与对应窗口余量，一步点选完成 `(节点, 模型)` 切换 |
| **右侧三标签工作区检查器（变更 / 文件 / 搜索）** | `RightInspectorState` + `DiffPanelState` + `GitHistoryState` + `FileExplorerState`/`FileViewerState` + `SearchPanelState` + `ReviewCommentDraft` + `ui/codeeditor.DiffView`/`View`/`FindBarView` | 40px 紧凑顶栏承载 **`变更` / `文件` / `搜索`** 三标签切换（持久化至 `prefs.json`，草稿态选中项目即可浏览与搜索）：<br>1. **`变更` 与提交历史**：独立 30px Diff 子工具条承载四视角下拉（`未提交` / `已暂存` / `最近一轮` / `相对基线`）、文件/行数汇总与 `Unified \| Split` 切换；支持单文件暂存/取消暂存/内联确认撤销、已暂存定向提交（`提交已暂存`）、Hunk 导航条（`第 1/N 处`）与只读整文件 `DiffView`（`ReadOnly=true, ShowCaret=false, Text=nil` + `chroma/v2` + 单 Hunk 回滚）；顶栏提供 **`查看提交历史`** 切换（`GitHistoryState` 懒加载分页、Merge `--first-parent` 差异、复制完整 Commit SHA、只读 `DiffView`、跳转文件面板与 `Escape` 退出返回实时 Diff，提交变更后自动 `MarkStale` 刷新）；<br>2. **`文件`（CRUD + 多标签轻编辑 + 代码大纲）**：复用 `worktree/files.go` / `files_crud.go` 路径安全校验，提供懒加载目录树、文件名快筛与内联 **`新建文件` / `新建文件夹` / `重命名` / 内联确认 `删除`**（新建文件自动进入编辑模式，重命名/删除实时同步已打开标签页、语法缩进规则与 Diff 视图），并向对话区与预览器暴露非阻塞版本化文件索引快照（`FileIndexSnapshotFor`）；多标签支持只读/轻编辑切换（`Text=nil` 防抢占输入法，`Ctrl+S` 保留 LF/CRLF 原子保存、`Ctrl+F` `FindBarView`、脏标签保护与外部修改/删除冲突提示）、内联 **`代码大纲`** 抽屉（Go 标准库 AST + Markdown 标题 + TS/JS/Python/Rust/TOML/YAML/JSON，FNV-1a 哈希缓存、符号筛选与点击直跳定位）、Markdown 预览（支持相对路径链接点击跳转同工作区目标文件与行号）/源码切换与 BGRA 图片灯箱；<br>3. **`搜索`**：`Ctrl+Shift+F` / `Cmd+Shift+F` 全局呼出并自动聚焦输入框，支持 `Aa` 大小写、`.*` 正则与路径 glob / `!排除` 过滤、按文件分组折叠及点击直跳目标行（切换工作区时延迟至实际打开 `搜索` 标签再扫描）；<br>4. **内联评审 `批注`**：Diff（Hunk 导航条与行号栏点击）与文件视图（选区/光标行）共享自动聚焦的 `ReviewCommentDraft`，支持 `回填输入框` 与 `直接发送`（会话推理中自动安全回落填入输入框）。 |
| **底部多标签内置终端** | `ui/editabletabs` + `internal/workbench/termview`（`gfx.RoleTerminal`） | 每线程独立多标签 PTY（含 `cvt` 应答回写协程防死锁），支持一键勾选注入 `/_s/<sid>~term` 线程算力环境变量 |
| **全局快捷键与命令面板** | `ui/command`（`command.View`）+ `ui.Dialog` + `internal/ui.ComplianceModal` | 按 OS 自适应展示 `Ctrl+K` / `⌘K` 快速切线程/切算力节点；``Ctrl+` `` 折叠终端；首次选外部节点或存量升级弹出共享合规确认弹窗 |

### 7.3 Viva UI 线程模型与零阻塞铁律

沿用 [PLAN_VIVA_MIGRATION.md](./PLAN_VIVA_MIGRATION.md#L106-L115) 线程约束：
1. 所有 Agent `stdin/stdout` 读写、Git CLI / `fsnotify` 监听、PTY 读写与 HTTP/SSE 桥接均运行在独立后台协程，**严禁阻塞 Viva 窗口主线程**；
2. 后台状态变更按性质分两类投递回 UI 线程：
   * **离散事件**（新增聊天消息、工具审批请求、权限结果、Toast）：走 `application.Delivery().Post(fn)`；
   * **高频流式更新**（`text_delta` 流式增量、PTY 输出、MeshSnapshot 刷新、Diff 防抖刷新）：各自绑定独立 `Delivery.NewLatest()` 槽位走 **`Delivery.PostLatest(slot, fn)`**，自动合并同一帧内的多次刷新，确保 60 FPS 丝滑且空闲时 0 帧提交。

---

## 8. 分阶段工程实施计划与验收关卡（与 PRD M0~M4 严格对齐）

> **前置收口状态**：[PLAN_VIVA_MIGRATION.md Step 5](./PLAN_VIVA_MIGRATION.md#L219-L234) 已完成（`go.mod` 已无 `wails/v3`，旧 React `frontend/` 已清理），直接在 **100% 纯 Go 单栈干净主干**上切出特性分支 **`feat/workbench`**，按以下 5 个可独立编译验证的阶段推进：

```mermaid
flowchart LR
    P0["Phase 0 (M0)\ncmd/ 双入口 + kernel.lock\n+ Gateway 会话路由/合规过滤\n+ Windows DACL Control API"] --> P1["Phase 1 (M1)\n双向 Attach-or-Embed\n+ internal/ui 接口解耦\n+ Agent 窄栏与三栏骨架"]
    P1 --> P2["Phase 2 (M2)\nClaude & Codex 适配器\n+ 块级 JSONL 持久化\n+ Turn 聚合归属/审批卡片"]
    P2 --> P3["Phase 3 (M3)\n同盘 Git Worktree 多线程\n+ 只读 CodeDiff 审查\n+ 纯 Go GPU 终端 (~term)"]
    P3 --> P4["Phase 4 (M4)\nAntigravity & 通用 ACP\n+ Hunk 回滚/快捷提交\n+ model@node 虚拟后缀"]
```

### Phase 0（M0）：同仓双入口、内核互斥锁、会话路由与完备本地控制面
* **改动范围**：
  * 将 `trayicon.png` / `appicon.png` 移入 `internal/ui/assets` 供双入口引用；拆分 `cmd/embermesh-node/main.go`（**沿用 `io.embermesh.app` 单实例锁兼容旧版升级**，构建产物保留 `embermesh.exe` 兼容入口）与 `cmd/embermesh-studio/main.go`（单实例锁 `io.embermesh.studio`）；新增 `build/darwin/Info-studio.plist`（不含 `LSUIElement`），更新 `Taskfile.yml`、CI 与三端打包脚本（清理 `nfpm.yaml` 历史 WebKitGTK 残留）；
  * 新增 `internal/gateway/session_route.go`、`internal/gateway/control_auth.go`，扩展 `internal/gateway/local.go`、`protocol.go` 与 `router.go`：支持全端点回环 `Host` 白名单与分层 `Origin` 校验、`/_s/<sid>[~term]` 前置 `session_token` 独立鉴权、`/_node/<selector>`、`forwardPath` 透传、Gemini `/v1beta/models/<model>:` 路径模型提取、**严格 `manual` 远端不可用返回 `503` 防静默回落本机**、**全路由模式未授权外部节点过滤**及 `SessionID`/`Source` 归属回传；
  * 在 `internal/config/config.go` 新增 `NodeAliases`；在 `internal/quota` 通过 `cliproxy.GlobalModelRegistry().GetModelsForClient(auth.ID)` 内存直读填充 `ProviderStatus.AvailableModels` 与 `QuotaPool.AvailableModels`，并在 `PeerNode`/`MeshSnapshot` 补齐 `Alias`、`IsApproved` 与 `PendingComplianceNodeIDs`；
  * 在 `internal/app/service.go` 落地 `gofrs/flock` `kernel.lock`、`runtime.json`（Unix `0600` + Windows `TOKEN_USER` Protected DACL）写入/清理、§3.3 全部控制面 REST Handler（含 `config`/`theme`/`PATCH lending`/`approve-nodes`/`credentials/*`/`nodes/{id}/alias`）挂载与 SSE 事件广播。
* **验收关卡**：
  * `go test -v -tags "$TS_TAGS" ./internal/...` 全部通过；
  * 新增网关并发与安全单测：验证用户配置非空 `LocalGatewayAPIKey` 时 `/_s/<sid>` 仍凭 `session_token` 正常鉴权；验证会话 A（`manual` 锁定远端，远端掉线返回 `503` 不偷烧本机）与会话 B（`smart_burn`）并发分流互不干扰；验证未授权搭子节点在 `smart_burn`/`failover` 下零静默命中、显式指定返回 `403 compliance_confirm_required`；验证网页 `Origin` 访问控制面、状态端点与推理端点均返回 `403`（而 `file://`/`app://` 桌面客户端访问 `/v1/*` 正常放行）；
  * 验证 `/_s/<sid>/v1/messages`、`/_s/<sid>/v1beta/models/gemini-4-neon-high:streamGenerateContent`、`/_s/<sid>/v1/models` 的协议与模型名嗅探准确；
  * 验证存量配置（`smart_burn` + 空 `approved_external_node_ids`，或以 Hostname 形式存储的确认条目）升级后在 `MeshSnapshot.PendingComplianceNodeIDs` 暴露并支持批量确认迁移。

### Phase 1（M1）：Attach-or-Embed 桥接、`internal/ui` 接口化解耦与 Viva Agent 窄栏/项目分组骨架
* **改动范围**：
  * 抽取 `internal/ui/backend.go`（`ui.MeshController` 接口），将现有 `internal/ui` 共享视图与托盘专属 `platform_*` 补丁彻底解耦；
  * 实现 `internal/workbench/bridge`（`EmbeddedBridge` + `RemoteNodeBridge`）及 `embermesh-node` 检测到 `kernel.lock` 被占用时的轻量待命接管逻辑；
  * 搭建 `internal/workbench/ui`（`app.WindowCustomTitlebar` + `TitlebarHeight: 42` + `ui.TitlebarInsets()` + `WindowControls`）最左侧 52px Agent 窄栏、左侧按项目划分的会话列（顶部 `+ 新建对话` 与 `+ 新建项目`）、直达式新对话页顶部项目/基线分支选择器、三栏 `ui.Splitter` 骨架、顶栏主权留底 `ui.Drawer`、设置弹窗（100% 复用 `AccountsView`/`NetworkView`）与输入框底部统一「节点×模型×额度」选择器（四色圆点与托盘 `SkyDot` 一致，清晰联动 `failover`/`manual`/`smart_burn` 与内联节点别名重命名）。
* **验收关卡**：
  * `viva/headless` 无头 UI 单测覆盖深浅主题切换、点击 `+ 新建对话` 直达新对话页并切换项目与基线分支、`+ 新建项目` 立即同步至左侧分组与页顶选择器、左侧 Agent 窄栏切换联动过滤各项目会话与机器模型/分池余量、统一选择器策略切换与内联重命名、单节点/批量合规确认弹窗；
  * 实测正向（Node 先开 → Studio Attach，Studio 私有工作集 **≤ 140 MB**，顶栏按钮无系统窗口控件遮挡，正常显示在任务栏/Dock 与 `Alt+Tab`，关窗零打扰）与反向（Studio 单文件 Embed → Node 后开轻量待命不覆写 `cpa-config.yaml` → 关 Studio 后 Node 自动初始化接管）双路径稳定通过。

### Phase 2（M2）：Claude Code & Codex 原生 Harness 驱动 + 块级持久化与屏障对齐聚合归属
* **改动范围**：
  * 实现 `internal/workbench/procutil`（Windows `CREATE_SUSPENDED` Job Object / Unix Setpgid）、`internal/workbench/store`（内存流式 + 回合块级合并 JSONL + 启动清扫残留 `studio/runtime/*` 令牌文件）与 `internal/workbench/harness`（`claude.go` `--settings` 合并校验与回合边界 `SetModel` + `codex.go` `env_key` 无明文传密、环境净化与权限映射 + 带 `120ms` 在途收口屏障的 `TurnAttributionAggregator`）；
  * 对接 `ui/messagescroller` + `ui/markdown`（`chroma/v2` 高亮）+ 工具调用折叠卡片 + 权限审批卡片 + 气泡底部零污染回合聚合归属脚标。
* **验收关卡**：
  * 使用 Mock CLI 脚本构建跨 Driver 共享契约测试套件（覆盖 `claude` / `codex`，后续 M4 复用至 `antigravity` / `acp`），验证 `go test ./internal/workbench/harness/...` 全绿（含 `(agent_path, call_id)` 并发子代理不冲突、`message_id` 分段、`redacted` 思考块、`permission_cancelled` 清理、SSE 晚于 stdout 到达不漏计、进程树回收、宿主机已有 `settings.json` 不倒挂不丢 `hooks`）；
  * 真实端到端测试：在 Studio 内启动 Claude Code 与 Codex 多步工具调用会话，**对话中途直接在输入框底部切算力节点与模型**，验证切节点 0 进程重启且气泡底部准确聚合显示请求次数、耗时、主模型与最新 5h 余量。

### Phase 3（M3）：新建项目/分支枚举、同盘 Git Worktree 多线程、Viva 只读整文件 `CodeDiff` 与纯 Go GPU 终端
* **改动范围**：
  * 实现 `internal/workbench/worktree`（`CreateProject`/`AddProject` 空仓库默认 `Direct`、`ListBranches` 枚举已有基线分支、首条消息延迟物化同盘兄弟目录受管 Worktree 并自动规避云同步目录与 monorepo、`core.longpaths=true`、`.env*` 可选拷贝、Direct 脏区保护、`pending_cleanup` 抗句柄锁死延迟清理、Windows 无黑框 `git` 封装、`fsnotify` `WalkDir` 子树动态监听、整文件 `components.DiffCodeLines` 加载、外部 IDE 唤起）并接入只读 `ui/codeeditor.DiffView`（`ReadOnly: true, ShowCaret: false, Text: nil` + `chroma/v2`）；
  * 实现 `internal/workbench/pty`（`go-pty v0.2.3`）+ `internal/workbench/termview`（`charm.land/cvt v1.1.0` + **无缓冲响应管道回写协程** + `gfx.RoleTerminal` 原生 GPU 渲染与光标 IME）并接入底部 `ui/editabletabs`（支持 `/_s/<sid>~term` 隔离注入）；更新 `THIRD_PARTY_NOTICES.md`。
* **验收关卡**：
  * 验证新建/导入项目（含 `git init` 空仓库自动 `Direct` 保护）与基线分支派生 `ember/<slug>-<short4>` Worktree；双 Worktree 线程并发修改同一仓库互不污染，右侧只读 `CodeDiff` ≤ 300 ms 刷新且不误抢输入法、底部终端跑 PowerShell/`vim`/`go test -v` 零死锁且不串入聊天气泡归属、外部 IDE 占句柄时删线程记入 `pending_cleanup` 不卡死；
  * 任务管理器验收：双 Worktree + Diff + 终端全开态内存 **Attach 模式 Studio ≤ 140 MB / Embed 模式 ≤ 240 MB**，空闲态 0.0% CPU。

### Phase 4（M4）：Antigravity CLI / 通用 ACP、单 Hunk 回滚/快捷提交与双载体 `model@node` 虚拟模型后缀
* **改动范围**：
  * 实现 `internal/workbench/harness/acp.go` 与 `antigravity.go`（对接 `agy --gemini-dir <isolated-dir> acp --process-per-session --disable-telemetry`，在独立目录写入 `modelProvider: "gemini"` + 显式 `toolPermission` + `customModelsConfig` 防 OAuth 与全局 Turbo 旁路，覆盖 `session/resume` 恢复后重发模型与模式、outside-turn 后台活动承接、Worktree 路径逃逸防护与自定义 ACP 配置表单，新增 ACP Agent 自动作为独立图标挂载到最左侧 Agent 窄栏）；
  * 基于 `CodeDiffResult.Hunks()` + `CodeDiffGutterAction` 实现单 Hunk 回滚（仅 `working` 模式，`git apply --reverse --check` 预检）与极简 Git 工具条（暂存 / 提交 / 合并回基线），与 PRD `S-DIFF-03`（P1，M4）对齐；
  * 在 `internal/gateway` 落地双载体 `model@node` 虚拟模型后缀（同时支持顶层 JSON Token `"model"` 安全替换与 `/v1beta/models/<model>@<node>:...` URL 路径剥离，先剥离再推断渠道、兼容 `@smart-burn`/`@smart_burn`、精准修正 `ContentLength`）。
* **验收关卡**：
  * 验证 `agy acp` 与自定义 ACP 脚本跑通跨 Driver 共享契约测试套件（`initialize -> session/new (或 session/resume 后重发模型/模式) -> session/prompt -> session/update -> session/request_permission / $/cancel_request -> outside-turn activity`），不改写宿主机 `~/.gemini/antigravity-cli/settings.json`，且气泡底部准确展示路径解析出的 `gemini-4-neon-high` 等模型名与节点归属；
  * 验证工作区模式下单 Hunk `--reverse --check` 预检回滚与快捷提交正常；
  * 验证外部客户端发送 JSON `"model": "gpt-5.3-codex@smart-burn"`（即使 Prompt 正文内包含 `"model":"foo@bar"` 字面文本也零误伤）以及 `/v1beta/models/gemini-4-neon-high@em-home:streamGenerateContent` 均精准路由、零 `Content-Length` 挂起；
  * 在无 Node.js / 无 WebView2 环境下仅凭 `CGO_ENABLED=0 go build` 一次编出双产物，`viva/headless` 全量回归测试通过。
