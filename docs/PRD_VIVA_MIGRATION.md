# 产品需求文档（PRD）：EmberMesh 桌面端由 Wails (WebView) 迁移至 Viva (GPU 原生 UI)

> **文档版本**：v1.1（新增浅色/深色/跟随系统三态主题规范）  
> **更新日期**：2026-12-26  
> **关联主文档**：[PRD.md](./PRD.md) · [TECH_SPEC.md](./TECH_SPEC.md) · [PLAN_VIVA_MIGRATION.md](./PLAN_VIVA_MIGRATION.md)  
> **核心目标**：将桌面宿主与托盘面板 UI 从 `Wails v3 + React (WebView2 / WKWebView / WebKitGTK)` 全面迁移至 **`vivaui/viva`（Go 原生 GPU 桌面 UI 框架）**，彻底消除浏览器引擎多进程内存开销与外部运行时依赖，保持 **100% 业务功能对齐**，并全新支持 **浅色 / 深色 / 跟随系统（Light / Dark / System）** 双外观主题。

---

> [!NOTE]
> 本文中关于 `internal/mcpserver`、Antigravity 侧边栏插件与 MCP 面板构建链路的内容为历史记录：该能力已在 `refactor(mcp): remove Antigravity plugin, built-in MCP server, and JS toolchain` 中整体移除。

## 1. 背景、现状痛点与迁移收益

### 1.1 现网实测资源瓶颈（Why Migrate）
作为一款需要 **7×24 小时常驻系统托盘（或挂载桌面迷你悬浮条）** 的开发者后台基础设施工具，当前基于 `Wails v3 + WebView2` 的架构在资源占用上存在结构性短板。

在 Windows 11 真实运行环境下的进程内存实测基线如下：

| 进程组件 | 进程数量 | Working Set 内存 | 占比 | 说明 |
| :--- | :---: | :---: | :---: | :--- |
| **`embermesh.exe`（Go 核心主进程）** | 1 | **126.0 MB**（Private 116.8 MB） | 23.0% | 含内嵌 `tsnet`/WireGuard + gVisor + `CLIProxyAPI/v8` + 本地网关 |
| `msedgewebview2.exe` (Browser 主控) | 1 | 142.3 MB | 26.0% | WebView2 宿主管理进程 |
| `msedgewebview2.exe` (Renderer 渲染) | 1 | 102.6 MB | 18.7% | V8 + Blink DOM/CSS 渲染进程 |
| `msedgewebview2.exe` (GPU 合成) | 1 | 89.6 MB | 16.4% | Chromium GPU 进程 |
| `msedgewebview2.exe` (Network / Storage / Crashpad) | 3 | 87.1 MB | 15.9% | `45.4 + 24.3 + 17.4 MB` 辅助服务进程 |
| **合计** | **7 个进程** | **547.6 MB** | **100%** | **仅 `380×560` 托盘小面板，WebView2 独占 421.6 MB（77%）** |

除内存开销外，WebView 方案还带来以下工程与分发痛点：
1. **常驻悬浮条无法“按需销毁止血”**：即使采用“隐藏到托盘时销毁 WebView”的折中手段，只要用户开启 `292×72` **迷你悬浮条模式（Mini Floating HUD）** 钉在屏幕角落看实时额度，6 个 Chromium 子进程就必须全天候驻留，吃满 400+ MB 内存；且每次销毁重建会有 150~300ms 的冷启动延迟与闪烁。
2. **办公内网环境外部运行时依赖**：Windows 裸机（尤其是精简版办公系统或隔离终端）可能缺失或被组策略禁用 `Edge WebView2 Runtime`，NSIS 安装包被迫捆绑在线 `WebView2 Bootstrapper`；Linux 构建与运行强依赖庞大的 `libgtk-4-dev` 与 `libwebkitgtk-6.0-dev`。
3. **双栈工具链与冗余脚手架**：维护一个紧凑的托盘工具却需要同时维护 `Node.js + pnpm + React + Vite + Tailwind + Wails 绑定生成器` 以及 `build/android`、`build/ios` 等冗余模板文件。

### 1.2 为什么选择 `vivaui/viva`
`github.com/vivaui/viva` 是面向 Go 1.26+ 的**纯 Go 优先、GPU 原生保留模式（Retained Scene Graph）桌面 UI 框架**：
- **零浏览器引擎**：直接对接操作系统窗口与原生图形/排版 API——Windows 走 `Win32 + Direct3D 11 + DirectWrite`，macOS 走 `Cocoa + Metal + CoreText`，Linux 走 `X11/Wayland + Vulkan + Pango`（无 GPU 环境自动回退内置 CPU 光栅化器）。
- **严格事件驱动（0% 闲置开销）**：界面无脏区变更时不跑帧循环、不轮询、0% Idle CPU、0 GPU 提交。
- **跨平台构建极度干净**：Windows 与 Linux 均基于 `purego` 动态加载系统库，支持 **`CGO_ENABLED=0` 纯 Go 编译**（无需 MinGW/GCC，Linux 直接告别 WebKitGTK）；仅 macOS 使用 `CGO_ENABLED=1` 对接 Cocoa/Metal，与 EmberMesh 现有 CI 完全契合。
- **原生 CJK 中文渲染与 IME 输入法支持**：直接调用系统级字体塑形与光标处输入法候选框（Caret Composition），无传统跨平台自绘框架的中文字体发虚、大字体包捆绑或无法输入中文问题。

### 1.3 迁移量化目标（Success Metrics / SLOs）

| 核心指标 | 迁移前（Wails v3 + WebView2） | 迁移后目标（Viva GPU 原生） | 核心收益 |
| :--- | :--- | :--- | :--- |
| **运行进程数** | 7 个进程（1 主进程 + 6 WebView2） | **严格 1 个原生单进程** | 彻底消除多进程树与孤儿进程隐患 |
| **托盘静默态总内存** | ~547.6 MB | **≤ 135 MB**（UI 层净增 ≤ 15 MB） | 内存直降 **~75%（节省 > 410 MB）** |
| **面板 / Mini HUD 常驻态内存** | ~547.6 MB | **≤ 155 MB** | 迷你悬浮条全天钉在桌面也极度轻量 |
| **空闲态 CPU / GPU** | Chromium 后台定时器微弱唤醒 | **0.0% CPU · 0 GPU 帧提交** | 零笔记本后台耗电 |
| **点击托盘唤醒延迟** | 预热态快，冷重建需 150~300ms | **≤ 16ms（单帧即时上屏）** | 即点即出，无白屏或 DOM 挂载闪烁 |
| **日常构建前置依赖** | Go + Node 22 + pnpm + Wails3 CLI + WebKitGTK(Linux) | **仅 `go build`**（Windows/Linux `CGO_ENABLED=0`） | 极简纯 Go 编译交付 |

---

## 2. 架构边界：保留项、重构项与清理项

本次迁移遵循 **“内核零改动、宿主做减法、桌面 UI 纯 Go 原生化、MCP 插件面板独立保留”** 的边界原则。

```mermaid
flowchart TB
    subgraph UI_Layer["全新纯 Go 原生桌面层 (internal/ui · Viva GPU Native)"]
        TRAY["系统托盘控制器 (Viva StatusItem + 五态色点动态图标)"]
        WIN_FULL["完整控制面板 (380×560 无边框悬浮窗)"]
        WIN_MINI["迷你悬浮条 HUD (292×72 可拖拽常驻小窗)"]
        DRAWERS["三大二级视图 (订阅凭证 / Agent 接入 / 网络与配对) + 合规确认弹窗"]
        PLATFORM["轻量平台窗口补丁 (internal/ui/platform_* · 单实例锁 / ToolWindow / 置顶)"]
    end

    subgraph Core_Layer["100% 原样保留的核心业务层 (零协议与网关回归风险)"]
        APP["internal/app · AppService (移除 Wails 依赖 · 进程内方法直调 & 原子快照订阅)"]
        GW["internal/gateway · :17890 全协议流式网关 & ≤32MB Failover"]
        MESH["internal/mesh · Embedded tsnet & WhoIs/HMAC 双重鉴权"]
        CPA["internal/cpa · Embedded CLIProxyAPI/v8 SDK & 本机凭证探测"]
        QUOTA["internal/quota · 双轨额度采集 & QuotaNormalizer"]
        MISC["internal/config · internal/agentcfg · internal/keepawake"]
        MCP["internal/mcpserver · Antigravity 侧边栏 MCP 服务 (内嵌独立 panel.html)"]
    end

    TRAY --> WIN_FULL
    WIN_FULL <-->|"单窗口动态尺寸切换"| WIN_MINI
    WIN_FULL --> DRAWERS
    PLATFORM --> WIN_FULL
    WIN_FULL <-->|"Go 进程内结构体直调 (零 JSON IPC 序列化)"| APP
    WIN_MINI <-->|"订阅快照变更 -> app.Invalidate 重绘"| APP
    APP --> GW & MESH & CPA & QUOTA & MISC & MCP
```

### 2.1 100% 保留不动模块（Out of Scope / Zero Touch）
1. **网格、协议与网关核心**：`internal/mesh`、`internal/cpa`、`internal/quota`、`internal/gateway`、`internal/keepawake`、`internal/config`、`internal/agentcfg` 业务逻辑与现有全部 Go 单元测试 **100% 原样保留**。
2. **Antigravity IDE 侧边栏 MCP App 面板**：
   - `internal/mcpserver/panel.html` 与 `integrations/antigravity/panel.html` 由 `frontend/mcp-app/main.ts` + `esbuild` 编译生成，**本身零 React、零 Tailwind、零 Wails 依赖**，运行在 Antigravity 宿主侧边栏内而非本机托盘进程。
   - 迁移时将 `mcp-app/` 与 `build-mcp-app.mjs` 独立归档至 `internal/mcpserver/ui/`（产物 `panel.html` 继续直接入库 `//go:embed`），确保日常编译 EmberMesh 主程序无需安装 Node.js，同时 Antigravity 插件侧边栏能力毫发无损。

### 2.2 改造与新增模块（In Scope）
1. **`internal/app/service.go` 纯净化解耦**：
   - 移除唯一一处 `github.com/wailsapp/wails/v3/pkg/application` 引用；
   - 将 `ServiceStartup(ctx, application.ServiceOptions)` 与 `ServiceShutdown()` 改为纯标准库签名 `Start(ctx context.Context) error` 与 `Shutdown() error`；
   - 保留 `RuntimeHooks`，并将 `Emit(name string, data any)` 升级为支持进程内强类型订阅回调（如 `OnSnapshotUpdated func(*MeshSnapshot)`、`OnFailover func(quota.FailoverEvent)`、`OnLoginRequired func(string)`），触发 Viva 窗口的线程安全重绘唤醒（`Invalidate`）。
2. **`internal/ui/`（全新 Viva 桌面界面包）**：
   - `internal/ui/theme`：暗色设计系统 Token、色彩语义、字体加载与 DPI 排版辅助；
   - `internal/ui/icons`：19 个矢量图标绘制原语（基于 Viva `gfx.Canvas` 路径绘制与位图缓存）；
   - `internal/ui/views`：主看板、`NodeCard` 组件、底部出借策略调优栏、迷你悬浮条 HUD、`AccountsView`、`AgentConfigView`、`NetworkView` 及合规确认 Modal；
   - `internal/ui/platform`：跨平台单实例互斥唤醒锁、系统托盘菜单与锚定定位、无边框拖拽、置顶切换及任务栏/Dock 隐藏属性。
3. **`main.go` 入口重写**：装配单实例锁、`AppService`、Viva `Application`、系统托盘 `StatusItem` 与面板窗口生命周期。

### 2.3 彻底下线与清理模块（Deprecation & Cleanup）
- 从 `go.mod` 移除 `github.com/wailsapp/wails/v3`；
- 删除 React 前端工程（`frontend/src/`、`frontend/bindings/`、Vite、Tailwind、`@wailsio/runtime`）；
- 删除未使用的 Wails 移动端与跨端冗余模板（`build/android/`、`build/ios/`、`build/config.yml` 中的 Wails 专属配置）；
- 移除 Windows NSIS 安装脚本中的 `wails3 generate webview2bootstrapper` 与 WebView2 在线下载安装逻辑；
- 移除 Linux CI 与打包脚本中的 `libwebkitgtk-6.0-dev` / `libgtk-4-dev` 依赖。

---

## 3. 视觉设计系统与深浅双主题规范（Design System & Dual-Theme Spec）

迁移至 Viva 后，不仅延续现有高密度、克制沉稳的极客美学（Linear / Raycast 风格），同时正式补齐**浅色模式（Light Mode）**与**跟随系统自动切换（System Auto）**能力，满足明亮办公环境与夜间编码的全天候视觉舒适度。

### 3.1 主题模式与系统联动规范（`V-THEME-01`）
- **三档外观配置（持久化于 `config.json` 的 `theme_mode` 字段）**：
  1. **`system`（默认 · 跟随系统）**：启动时读取操作系统当前明暗偏好（Viva `app.SystemAppearance()`），并通过 `app.WatchSystemAppearance` 实时监听系统日夜主题切换，毫秒级自动重绘窗口与原生菜单外观（`app.SetNativeAppearance`），无需重启；
  2. **`light`（浅色模式）**：强制应用清爽高对比度浅色面板（Zinc-50 暖白画布 + 纯白悬浮卡片 + 深灰微边框）；
  3. **`dark`（深色模式）**：强制应用深邃暗色面板（`#09090B` 画布 + 半透明微光卡片边框）。
- **双入口便捷切换**：
  - **顶栏快捷切换**：主面板顶栏工具簇提供主题图标按钮（太阳 / 月亮 / 自动图标），点击即可循环或一键切换深浅外观并实时落盘；
  - **设置页显式选择**：“网络与配对设置”视图顶部提供 `跟随系统` / `浅色` / `深色` 三段式选择器。

### 3.2 深色 / 浅色双套语义色彩 Token 对照表

> [!IMPORTANT]
> **浅色模式对比度防踩坑要求**：严禁将深色模式下的高亮荧光色（如 `#FBBF24` 亮黄、`#34D399` 亮绿）或银白色品牌火焰左半边直接照搬到白底上。浅色模式必须切换为 600 级高可读性色阶，保证 `10.5px ~ 12px` 小字号满足 WCAG AA 对比度。

| Token 名称 | 深色模式 (Dark Mode) | 浅色模式 (Light Mode) | 适用场景 |
| :--- | :--- | :--- | :--- |
| `BgCanvas` | `#09090B` | `#FAFAFA` (Zinc-50) | 主窗口、Mini HUD 与二级视图画布底色 |
| `BgModal` | `#111114`（遮罩 `rgba(0,0,0,0.78)`） | `#FFFFFF`（遮罩 `rgba(9,9,11,0.40)`） | 合规确认弹窗主体背景与背后遮罩 |
| `SurfaceCard` | `rgba(255, 255, 255, 0.025)` | `#FFFFFF` | 常规节点卡片、输入框、渠道折叠框底色 |
| `SurfaceHover` | `rgba(255, 255, 255, 0.045)` | `#F4F4F5` (Zinc-100) | 卡片与次级图标按钮悬停态 |
| `SurfaceActive` | `rgba(255, 255, 255, 0.05)` | `#F4F4F6` / `#FFFFFF` | 当前选中路由节点卡片背景 |
| `SegTrackBg` | `rgba(255, 255, 255, 0.035)` | `#EFEFF1` | 三段式分段选择器轨道槽底色 |
| `SegActiveBg` | `#27272A` | `#FFFFFF`（带微边框） | 三段式分段选择器激活滑块底色 |
| `CodeBlockBg` | `rgba(0, 0, 0, 0.45)` | `#F4F4F5` | Agent 接入配置片段与设备码展示底色 |
| `BorderSubtle` | `rgba(255, 255, 255, 0.06)` | `rgba(24, 24, 27, 0.09)` (`#E4E4E7`) | 顶栏/底栏分割线、常规卡片 1px 微边框 |
| `BorderActive` | `rgba(255, 255, 255, 0.16)` | `rgba(24, 24, 27, 0.28)` (`#18181B`/28%) | 当前选中卡片边框、输入框聚焦态边框 |
| `TextPrimary` | `#FAFAFA` | `#09090B` (Zinc-950) | 节点名、主标题、核心激活文字 |
| `TextSecondary` | `#D4D4D8` / `#A1A1AA` | `#3F3F46` (Zinc-700) | 百分比读数、次要状态标签、代码块正文 |
| `TextMuted` | `#71717A` | `#71717A` (Zinc-500) | 辅助说明、未选中分段文字、时间戳 |
| `AccentPrimaryBtn` | 底 `#F4F4F5` · 字 `#09090B` | 底 `#18181B` · 字 `#FAFAFA` | 主操作按钮（登录、确认切换、导入、写入、保存） |
| `SemanticEmerald` | `#34D399` | 字/点 `#059669` · 条 `#10B981` | 本机健康额度、`>40%` 进度条、P2P 直连圆点、可借用 |
| `SemanticAmber` | `#FBBF24` | 字/点 `#D97706` · 条 `#F59E0B` | `16%~40%` 进度条、`≤1h` 临期预警、DERP 中继、防休眠开启 |
| `SemanticRose` | `#FB7185` / `#F43F5E` | 字 `#E11D48` · 底 `rgba(225,29,72,0.08)` | `≤15%` 或已耗尽进度条、错误横幅、断开借用按钮 |
| `SemanticSky` | `#38BDF8` | `#0284C7` (Sky-600) | 正在消耗个人远端设备额度指示点 |
| `SemanticViolet` | `#A78BFA` | `#7C3AED` (Violet-600) | 正在消耗熟人搭子设备额度指示点 |
| `BrandFlameLeft` | `#ECEEF2 -> #CFD4DC` (亮银) | `#52525B -> #3F3F46` (深钛灰) | 品牌双色火焰图标左半翼自适应，避免浅色底隐形 |

### 3.2 字体排版与 DPI 缩放规范
- **英数主字体**：通过 `//go:embed` 内嵌现有 `Inter-Medium.ttf`（用于标题、指标、按钮），等宽代码/IP/延迟/百分比使用系统原生等宽字体（`Consolas` / `Cascadia Mono` / `SF Mono` / `JetBrains Mono`），所有动态数值区域强制对齐宽度（Tabular Numerals），防止倒计时或百分比变化时文字抖动。
- **中文回退链**：依托 Viva 原生排版后端自动回退系统清晰中文字体（Windows: `Microsoft YaHei UI`；macOS: `PingFang SC`；Linux: `Noto Sans CJK SC`）。
- **高分屏 Per-Monitor DPI 自适应**：在 Windows `100% / 125% / 150% / 200%` 及 macOS Retina 缩放下，逻辑尺寸（`380×560` 与 `292×72`）自动按显示器 DPI 比例清晰放大，1px 微边框对齐物理像素网格不发虚。

### 3.3 动效与零闲置耗电红线
- **严禁常驻无意义帧循环**：当窗口未处于推理请求或手动刷新状态时，**动画定时器必须完全挂起（0 FPS 提交）**。
- **按需低功耗状态动效**：
  - 仅在 `outbound.in_flight_count > 0`（推理进行中）、`len(active_streams) > 0`（正被外部借用）或 `refreshing == true`（手动点击刷新探测中）时启动状态指示动画；
  - 一旦窗口隐藏至系统托盘（`!IsVisible()`），立即暂停一切 UI 界面层动画计算。

---

## 4. 桌面宿主、系统托盘与窗口行为需求（`V-WIN-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **V-WIN-01** | 单实例互斥与二次唤醒 | **P0** | 进程启动后、在初始化 `tsnet` 与 `CLIProxyAPI` **之前**抢占用户级单实例锁（标识 `io.embermesh.app`）：<br>1. 若检测到已有实例运行，通过本地进程间信令通知主实例弹出并聚焦面板，当前新进程在 **50ms 内静默退出**（严禁触碰 `cpa-config.yaml` 或 `tsnet` 状态目录）；<br>2. 主实例收到唤醒信号后，恢复显示当前模式的悬浮窗并置前。 |
| **V-WIN-02** | 静默启动参数兼容 | **P0** | 完整兼容命令行参数 `--silent` 与 `--minimized`：<br>- 携带上述参数启动（如开机自启、MCP 插件后台静默拉起守护进程）时，仅初始化后台网关与系统托盘图标，**不弹出主面板**；<br>- 常规双击启动时，就绪后自动在托盘附近弹出面板。 |
| **V-WIN-03** | 系统托盘五态图标与菜单 | **P0** | 基于 Viva `AddStatusItem` 构建系统托盘：<br>1. **macOS**：启用 `Template: true` 模板图标自动适配浅/深色菜单栏，并支持动态更新状态栏文字标签（`UpdateTray`）；<br>2. **Windows / Linux**：复用现有 `RenderTrayIconWithBadge` 渲染五态右下角状态圆点（翠绿：本机额度 / 活力橙：消耗远端额度 / 青色：正被他人借用 / 琥珀黄：低余量或待登录 / 玫红：额度耗尽），转换为 `app.StatusIcon` RGBA 缓冲区实时刷新图标与悬停 Tooltip；<br>3. **点击与右键菜单**：左键单击切换面板显示/隐藏；右键菜单包含 `打开面板`、`重置窗口位置`、分隔线、`退出 EmberMesh`（触发 `AppService.Shutdown()` 优雅回收 `tsnet`、网关与防休眠句柄后退出）。 |
| **V-WIN-04** | 无边框悬浮窗、置顶与任务栏隐藏 | **P0** | 1. **无系统边框（Frameless）**：去除操作系统原生标题栏与最大化/最小化按钮，固定尺寸不可拖拽边缘拉伸；<br>2. **免任务栏 / 免 Dock 干扰**：Windows 注入 `WS_EX_TOOLWINDOW` 扩展样式（不在底部任务栏与 `Alt+Tab` 产生占位图标），macOS 设置 `ActivationPolicyAccessory`（不在 Dock 显示图标）；<br>3. **置顶控制（Pin）**：默认开启窗口置顶（`AlwaysOnTop = true`），支持通过顶栏“图钉”按钮动态切换置顶/非置顶；当取消置顶且不处于 Mini HUD 模式时，点击窗口外部失焦自动隐藏回托盘。 |
| **V-WIN-05** | 托盘锚定定位、拖拽记忆与双模式伸缩 | **P0** | 1. **初始锚定与位置重置**：首次打开或点击托盘右键 `重置窗口位置` 时，基于托盘 `StatusAnchor` / 鼠标屏幕工作区坐标自动定位在托盘图标旁（留 5~6px 间距）；<br>2. **自定义拖拽坐标记忆**：按住主面板顶栏或 Mini HUD 空白处可自由拖拽移动窗口；后续左键点击托盘隐藏再呼出时，**保留用户拖拽后的位置**；<br>3. **完整态 ↔ 迷你态无缝伸缩**：支持在 `380×560`（完整面板）与 `292×72`（Mini HUD）之间即时变形；从 `292×72` 展开回 `380×560` 时，自动检测当前显示器工作区（`WorkArea`）并向内回弹修正越界坐标（留 6px 安全边距），确保底部出借栏不被任务栏遮挡。 |

---

## 5. 界面功能 1:1 迁移需求明细（`V-UI-*`）

所有现有桌面交互与业务边界须与当前版本严格 1:1 对齐，不缩水任何配置项或状态提示。

### 5.1 完整控制面板（Full Mode `380×560`）

#### V-UI-01：极简无边框顶栏（Top Bar，高 40px，支持拖拽）
- **左侧网关状态胶囊**：品牌火焰图标 + 网关存活圆点（运行中翠绿 / 未就绪琥珀黄）+ 等宽网关地址（默认 `127.0.0.1:17890`）；点击一键将 `http://<gateway_addr>/v1` 写入系统剪贴板，并在 1.6 秒内切换显示 `已复制 /v1`。
- **右侧快捷工具簇**（从左至右）：
  1. `接入` 胶囊按钮（终端图标 + 文字）-> 切入 **Agent 接入配置视图**；
  2. 竖向微分割线；
  3. `订阅凭证` 图标按钮（钥匙图标）-> 切入 **订阅凭证管理视图**；
  4. `防系统休眠` 图标开关（咖啡杯图标）-> 直接切换 `keep_awake`，开启时呈琥珀色微高亮底色；
  5. `外观主题切换` 图标按钮（太阳/月亮/自动图标）-> 循环切换 `跟随系统 -> 浅色 -> 深色` 并即时重绘保存；
  6. `网络与配对设置` 图标按钮（滑块图标）-> 切入 **网络与配对视图**；
  7. `迷你悬浮条模式` 图标按钮（画中画图标）-> 窗口立即收缩为 `292×72` Mini HUD；
  8. `窗口置顶` 图标开关（图钉图标）-> 切换 `AlwaysOnTop`，激活态高亮；
  9. `收起到托盘` 图标按钮（横线图标）-> 隐藏窗口至系统托盘。

#### V-UI-02：实时出站路由看板与请求归属流水（Hero Telemetry Section）
- **首行概览**：左侧显示 `正在消耗`（有在途请求时）或 `当前路由`；右侧显示会话请求计数 `本机 X · 远端 Y` 以及 `流水 N` 展开/收起按钮（带旋转箭头）。
- **主路由焦点行**：
  - 左侧四色语义圆点 + 当前生效节点大号标题：
    - 本机且已有凭证：翠绿圆点 + `本机自有额度`；
    - 本机但无任何凭证：琥珀圆点 + `本机` + 琥珀色小字 `未配置凭证`，右侧显示 `去配置 ->` 快捷跳转；
    - 熟人搭子节点：紫罗兰圆点 + `搭子 · <备注名或主机名>`；
    - 个人远端节点：天蓝圆点 + `远端 · <备注名或主机名>`。
  - 右侧在途胶囊：当 `in_flight_count > 0` 时展示闪电图标 + `推理中 · <active_provider>`。
- **可展开请求流水抽屉（最大高度约 112px，内部独立滚动）**：
  - 无记录时显示引导文案：`暂无请求记录。发起 Agent 对话后将在此显示每轮额度归属。`
  - 有记录时逐行展示最近 15 条出站记录：`HH:MM:SS` 时间戳 + 归属节点胶囊（`本机` 或远端节点名）+ 模型/渠道名（超长省略）+ 故障转移黄字标记 `转移`（若 `was_failover`）+ 耗时（`<1000ms` 显示 `Xms`，否则 `X.Xs`）。

#### V-UI-03：组网引导条与通知横幅（Onboarding & Toasts）
- **Tailscale 免提权组网引导卡片**：仅当 `mesh_state != "Running"` 时展示；显示网络图标、当前组网状态（`NeedsLogin` 显示 `连接 Tailscale 组网` 及 `免管理员权限 · 用户态 WireGuard 直连`）；若有 `loginURL` 提供一键复制按钮，右侧提供高亮 `登录` 按钮（调用 `StartTailscaleLogin(true)` 拉起默认浏览器）。
- **自动故障转移 Toast**：收到 `mesh:failover_triggered` 事件时展示 `<原节点> <中文拒绝原因>，已切换至 <新节点>`（覆盖 `触及保留底线`、`对方已锁定`、`未进入临期窗口`、`达到并发上限`、`上游限流`、`连接超时` 6 种精确映射），6 秒自动消隐或点击 `×` 关闭。
- **异常错误横幅**：操作报错时展示玫红色边框错误横幅，支持点击 `×` 关闭。

#### V-UI-04：三档路由策略选择器与算力节点卡片列表（Routing & NodeCards）
- **三段式路由分段选择器**：`手动指定 (manual)` / `自动转移 (failover)` / `临期优先 (smart_burn)`，点击即时调用 `SetRoutingPolicy` 持久化并刷新快照。
- **列表标题栏**：左侧动态显示 `算力节点 · X 在线 (Y 搭子)`；右侧 `刷新` 按钮（点击调用 `RefreshMesh()` 主动探测延迟与额度）。
- **可滚动节点卡片区（`NodeCard`，占满中间弹性高度）**：
  - **排列顺序**：远端节点列表在前，本机节点卡片在后。
  - **卡片头部**：
    - 设备图标（本机：笔记本；搭子：双人；个人远端：服务器）+ 主机名 + 角色/备注徽章（优先 `owner_label`，否则 `本机` / `搭子`）；
    - 次行链路遥测：本机显示 `回环直连 · 0ms`；离线显示 `离线`；在线直连显示绿点 + `P2P 直连 · Xms`；中继显示黄点 + `中继 <DERP区域> · Xms`；远端节点额外追加对端出借策略摘要（`· 已锁定` / `· 临期开放 (≤Xm)` / `· 留底 X%`）；
    - 右侧操作区：搭子节点支持 `屏蔽` / `恢复` 切换（`SetPeerBlocked`，屏蔽后卡片半透明禁用）；当前选中节点显示绿点 + `当前`（`smart_burn` 模式下显示 `临期路由`），未选中节点显示 `切换`（个人设备）或 `借用`（搭子设备）按钮；点击整张可用卡片亦可直接触发切换。
  - **多渠道与多额度池折叠面板**：
    - 无可用凭证时：本机显示盾牌图标 + `未配置本地凭证 · 零敏感落盘` + `配置 ->` 按钮；远端显示 `同步异常: <err>` 或 `未共享可用订阅凭证`。
    - 有凭证时：每个 `ProviderStatus` 独立成框，支持**点击标题栏折叠/展开**：
      - 标题栏左侧：旋转箭头 + 渠道与套餐组合名（如 `Codex Pro`、`Claude Max`、`Claude 与 GPT · Ultra`、`Gemini Argon`、`Copilot`）；
      - 标题栏右侧：折叠态下显示紧凑等宽摘要（如 `5h 82% · 周 83%` 或各子池摘要），远端节点显示 `可借用`（翠绿）或 `受限`（暗灰）；
      - 展开态窗口行：同时兼容**分组子池（`pools[]`，虚线分隔每个模型池）**与**单层窗口（`windows[]`）**；每行固定四列对齐：`窗口标签 (40px)` + `细圆角进度条 (高 3.5px，按剩余比例与状态四色渲染)` + `右对齐百分比 (32px)` + `右对齐重置倒计时 (68px：未激活 / 运行中 / XhYm重置 [5h窗口≤1h琥珀色高亮] / XhYm恢复 / 已耗尽)`。

#### V-UI-05：底部主权出借策略栏（Lending Policy Footer）
- **标题与摘要开关**：左侧 `出借策略`；右侧显示 `留底 X% · 并发 Y` + 展开箭头，点击切换显示**数值微调面板**。
- **三档出借分段选择器**：`锁定 (locked)` / `常规 · 留X% (shared_with_reserve，激活带绿点)` / `仅临期 (expiring_only，激活带黄点)`。
- **可展开数值微调面板（3 列网格数值输入）**：
  1. `5h 保留%`（范围 `0 ~ 95`）；
  2. `临期(分钟)`（范围 `5 ~ 240`）；
  3. `并发上限`（范围 `1 ~ 3`）；
  修改后即时校验范围并调用 `UpdateHostPolicy` 保存。
- **在途借用监控 / 空闲贡献统计底栏**：
  - 当 `len(active_streams) > 0`：展示高亮边框条 + 绿点指示 + `<借用方设备名> 借用中 ×N` + 玫红色 `断开` 按钮（点击调用 `KillBorrowedStreams()` 立即切断全部外部借用流）；
  - 当无外部借用：安静展示 `空闲` 与本地累计贡献统计 `今日代跑 X · 限流接管 Y`。

---

### 5.2 迷你悬浮条模式（Mini Floating HUD `292×72`）

- **V-UI-06 紧凑双行布局（全区域除按钮外均可按住拖拽）**：
  - **第一行**：左侧为品牌火焰图标 + 四色路由状态点 + 当前消耗源名称（`本机自有额度` / `本机 · 未配置凭证` / `搭子 · <节点>` / `远端 · <节点>`，超长截断）；右侧为可选 `推理中` 胶囊（`inFlight` 时显示）+ `展开完整面板` 图标按钮 + `收起到系统托盘` 图标按钮。
  - **第二行**：左侧弹性宽度 `3px` 进度条（反映当前生效路由节点的主窗口最佳剩余百分比 `getBestRemainingPct`，颜色与路由状态点一致）+ 右侧等宽百分比（如 `82%` 或 `--`）+ 会话本机/远端计数比（如 `12/5`）。

---

### 5.3 三大二级视图与合规确认弹窗（Drawers & Modal）

二级视图在 `380×560` 窗口内以全屏推入/切换视图呈现，顶部统一配备 `44px` 可拖拽返回栏（`<- 返回` 按钮 + 视图标题）。

| 需求编号 | 视图名称 | 优先级 | 详细交互与字段要求 |
| :--- | :--- | :---: | :--- |
| **V-UI-07** | **订阅凭证管理视图** (`AccountsView`) | **P0** | 1. **本机已登录账号自动探测区**：调用 `DetectLocalCredentials()` 列出本机已登录的 Antigravity / Codex / Claude Code 账号（展示客户端名称、`已同步` 绿标、账号提示与来源路径）；支持右上角 `扫描`、`全部同步`（`SyncLocalCredentials("all")`）及单项 `一键导入` / `重新同步`。<br>2. **进行中 OAuth 授权卡片**：发起登录后每秒轮询 `PollProviderOAuth(state)`；支持一键 `复制链接`；当属于 Device Flow（如 GitHub Copilot 返回 `user_code`）时，醒目展示大号琥珀色等宽设备验证码与 `复制验证码` 按钮；非 Device Flow 时提供**手动回调 URL 粘贴输入框 + `提交` 按钮**（调用 `SubmitProviderOAuthCallback`，并妥善兼容 `already completed` 状态）。<br>3. **2×2 浏览器授权入口矩阵**：`OpenAI Codex (推荐)`、`Claude Code (Anthropic)`、`Google Antigravity (Google)`、`GitHub Copilot (GitHub)`，点击调用 `StartProviderOAuth(id, true)`。<br>4. **本机已托管凭证列表**：调用 `ListLocalCredentials()`；为 0 条时展示盾牌图标与“零落盘无号模式”隐私说明卡片；有凭证时展示大写渠道名、`plan_type` 徽章、邮箱/文件名及 `移除` 按钮（`RemoveLocalCredential`）。 |
| **V-UI-08** | **Agent 接入配置视图** (`AgentConfigView`) | **P0** | 调用 `GetAgentConfigSnippets()` 渲染全部下游工具接入卡片（Codex CLI、Claude Code、Gemini CLI、通用环境变量等）：<br>- 卡片头部显示工具名称、说明文案、`复制` 按钮（复制 `snippet` 至剪贴板并反馈 `已复制` 1.8s）；<br>- 若 `can_auto_write == true`，展示高亮 `写入` 按钮，点击调用 `ApplyAgentConfig(id)` 一键写入对应配置文件并在顶部展示成功/失败状态条；<br>- 卡片下部以深色代码块展示完整多行等宽配置片段（自动换行防横向溢出）。 |
| **V-UI-09** | **网络与配对设置视图** (`NetworkView`) | **P0** | 提供完整可滚动表单（所有输入框支持中文输入法、光标移动、选区、快捷键复制粘贴全选）：<br>0. `界面外观`（三段式选择：`跟随系统` / `浅色` / `深色`，点击即时预览生效并随配置持久化）；<br>1. `节点备注名（对端可见）`（文本输入，如“家里主力机”）；<br>2. `搭子配对密钥（HMAC-SHA256）`（等宽输入 + 右上角 `生成密钥` 按钮调用 `GeneratePairingSecret()` 自动填入并复制到剪贴板 + `复制` 按钮）；<br>3. `AI 出站代理（仅用于海外模型 API）`（等宽输入，如 `socks5://127.0.0.1:7890`）；<br>4. `内网组网代理（可选，受限办公网连 DERP）`（等宽输入）；<br>5. `Control URL（可选，私有 Headscale）`（等宽输入）；<br>6. `Tailscale AuthKey（可选）`（**密码掩码输入** `••••••`）；<br>7. `本地网关鉴权密钥（可选）`（等宽输入）；<br>8. `同渠道耗尽时允许跨协议兜底`（整行可点击 Toggle Switch 开关卡片）；<br>9. 底部固定栏 `保存更改` 按钮：依次调用 `UpdateNetworkConfig` 与 `UpdateHostPolicy` 热更新并显示 `配置已热更新并保存`。 |
| **V-UI-10** | **远端切换合规确认弹窗** (`ComplianceModal`) | **P0** | 落实主 PRD `U-03`：首次点击未授权远端/搭子节点触发 `COMPLIANCE_CONFIRM_REQUIRED` 时，在窗口上层覆盖半透明暗色遮罩与圆角确认框，展示目标主机名（区分 `搭子设备` / `你的远端设备`）与 3 条安全边界提示，提供 `取消` 与 `确认切换`（传 `confirmExternal = true` 完成切换并记住授权）。 |

---

## 6. 构建、打包与跨平台 CI 变更规范

### 6.1 推荐工程目录演进

```text
embermesh/
├── main.go                          # Viva 桌面宿主入口：单实例锁 -> AppService -> Viva 托盘与悬浮窗
├── go.mod                           # 移除 wails/v3，引入 github.com/vivaui/viva
├── Taskfile.yml                     # 纯 Go 构建与打包任务（不再强依赖 Node/pnpm/wails3）
├── build/                           # 精简后的三端打包资源（Windows .ico/.manifest/NSIS、macOS .plist/.icns、Linux .desktop）
└── internal/
    ├── ui/                          # 【新增】Viva GPU 原生桌面 UI 层
    │   ├── app.go                   # 窗口控制器、托盘 StatusItem、Full/Mini 模式切换与事件桥接
    │   ├── theme.go                 # 色彩 Token、内嵌 Inter 字体与排版样式表
    │   ├── icons.go                 # 19 个矢量图标绘制与缓存
    │   ├── view_dashboard.go        # 顶栏、路由 Hero、请求流水、节点卡片列表、底部出借栏
    │   ├── view_mini.go             # 292×72 迷你悬浮条视图
    │   ├── view_accounts.go         # 订阅凭证探测、OAuth 登录与托管视图
    │   ├── view_agents.go           # Agent 一键接入视图
    │   ├── view_network.go          # 网络与搭子配对设置表单视图
    │   ├── modal_confirm.go         # 远端切换数据合规确认弹窗
    │   └── platform_{windows,darwin,linux}.go  # 单实例唤醒锁、WS_EX_TOOLWINDOW、置顶与托盘定位辅助
    ├── mcpserver/
    │   ├── panel.html               # Antigravity 侧边栏单文件 UI（已构建产物直接 embed）
    │   └── ui/                      # 原 frontend/mcp-app 迁入此处，仅在修改 MCP 面板时按需运行 esbuild
    ├── app/                         # 纯 Go 业务协调层（彻底零 UI 框架依赖）
    ├── config/
    ├── cpa/
    ├── gateway/
    ├── keepawake/
    ├── mesh/
    └── quota/
```

### 6.2 三端编译矩阵与裁剪红线

所有平台编译**必须继续携带 Tailscale 官方裁剪 Tags**（物理关闭日志外传与无关云模块）：
`TS_PRUNE_TAGS="ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"`

| 目标平台 | `CGO_ENABLED` | 图形与窗口后端 | 编译参数与打包变更 |
| :--- | :---: | :--- | :--- |
| **Windows (`amd64` / `arm64`)** | **`0`** | Win32 + Direct3D 11 + DirectWrite (`purego`) | `go build -tags "$TS_PRUNE_TAGS" -trimpath -ldflags="-w -s -H windowsgui"`；使用轻量 Go 工具（如 `goversioninfo` / `rsrc`）生成图标与高分屏 DPI Manifest `.syso`；NSIS 安装脚本**彻底移除 WebView2 Bootstrapper**，做到 100% 纯离线单 `.exe` 即拷即用。 |
| **Linux (`amd64` / `arm64`)** | **`0`** | X11/XCB + Vulkan + Pango (`purego`，可选 `-tags vivagtk` 支持原生 Wayland) | `go build -tags "$TS_PRUNE_TAGS" -trimpath -ldflags="-w -s"`；CI 直接移除 `libwebkitgtk-6.0-dev` 与 `libgtk-4-dev` 安装步骤，构建速度大幅提升。 |
| **macOS (`arm64` / `amd64`)** | **`1`** | Cocoa + Metal + CoreText (`cgo`) | `MACOSX_DEPLOYMENT_TARGET=12.0 go build -tags "$TS_PRUNE_TAGS" -trimpath -ldflags="-w -s"`；打包 `.app` Bundle 时 `Info.plist` 设置 `LSUIElement = true` 确保启动瞬间零 Dock 图标跳动。 |

---

## 7. 技术风险识别与应对预案

| 风险项 | 风险等级 | 影响分析 | 架构应对预案 |
| :--- | :---: | :--- | :--- |
| **1. Viva 处于 Pre-1.0 (`v0.7.x`) 阶段，后续次版本可能有 API 调整** | 中 | 直接在业务层裸调 Viva API 可能导致未来升级框架时改动面散落 | 1. `go.mod` 严格锁定经实测验证的 Viva Release Tag；<br>2. 所有 Viva 依赖严格收敛在 `internal/ui/` 目录内，`internal/app` 及以下包保持 100% 纯标准 Go，零 Viva 类型泄漏。 |
| **2. 托盘悬浮小工具的跨平台特化窗口控制（隐藏任务栏占位、动态置顶、任意区无边框拖拽）** | 中 | 通用桌面框架的高层 `app.Config` 未必覆盖所有平台特定窗口扩展位（如 Windows `WS_EX_TOOLWINDOW`） | 在 `internal/ui/platform_{windows,darwin,linux}.go` 封装极薄的原生窗口句柄补丁层：Windows 下通过 `golang.org/x/sys/windows` 纯 Go `syscall` 调用 `user32.dll`（`SetWindowLongPtrW`、`SetWindowPos`、`ReleaseCapture` + `WM_NCLBUTTONDOWN` 原生丝滑拖拽），**依然保持 `CGO_ENABLED=0`**。 |
| **3. 19 个自定义线性与渐变品牌图标在非 DOM 环境下的清晰度** | 低 | Viva 不内置浏览器级动态 DOM SVG 引擎 | 品牌双色火焰图标使用高倍率预渲染抗锯齿位图或 `gfx.Canvas` 渐变路径；其余 18 个几何线性图标（12~16px）直接在 `internal/ui/icons.go` 中用 `gfx.Canvas` 矢量线段/圆弧原语绘制，任意 DPI 缩放下锐利无锯齿且零外部资源开销。 |

---

## 8. 分阶段研发里程碑与验收标准（Roadmap & Acceptance Criteria）

### Phase 1：架构解耦与 Viva 宿主窗口原型（PoC 止血验证）
- **交付内容**：
  1. 剥离 `internal/app/service.go` 对 `wails/v3` 的导入，单元测试全绿；
  2. 实现单实例互斥锁（`V-WIN-01`）、`--silent` 参数支持（`V-WIN-02`）、Viva 系统托盘五态动态图标与右键菜单（`V-WIN-03`）；
  3. 跑通 `380×560` 无边框面板与 `292×72` 迷你悬浮条模式自由伸缩、无边框拖拽、置顶切换及任务栏/Dock 隐藏（`V-WIN-04`、`V-WIN-05`）。
- **准出验收红线**：
  - Windows 任务管理器确认**仅有 1 个 `embermesh.exe` 进程**（0 个 `msedgewebview2.exe`）；
  - 托盘静默与 Mini HUD 常驻下 Working Set **≤ 155 MB**，静止态 CPU 稳定为 **0.0%**。

### Phase 2：主控制面板与迷你悬浮条 1:1 还原
- **交付内容**：
  1. 完成 `internal/ui/theme.go` 与 `icons.go` 全部 19 个图标；
  2. 完成顶栏复制网关与快捷开关（`V-UI-01`）、实时出站额度归属与可展开请求流水（`V-UI-02`）、Tailscale 组网引导与 Failover Toast（`V-UI-03`）；
  3. 完成三档路由分段器、可滚动 `NodeCard`（含多渠道/多池折叠展开、四色进度条、重置倒计时、搭子拉黑恢复）（`V-UI-04`）；
  4. 完成底部三档主权出借策略、3 项数值微调器、在途借用一键断开（`V-UI-05`）、Mini HUD 实时进度条（`V-UI-06`）以及远端切换合规确认弹窗（`V-UI-10`）。

### Phase 3：三大二级视图与文本/IME 交互闭环
- **交付内容**：
  1. 完成 **订阅凭证管理视图**（本机已登录凭证探测与一键导入、4 大渠道 OAuth 轮询、Copilot 设备码展示、手动回调 URL 粘贴兜底、已托管凭证移除）（`V-UI-07`）；
  2. 完成 **Agent 接入配置视图**（代码片段展示、剪贴板复制、一键自动写入本地 CLI 配置）（`V-UI-08`）；
  3. 完成 **网络与配对设置视图**（7 个输入框含中文 IME 输入与 AuthKey 密码遮罩、HMAC 配对密钥生成、跨协议兜底开关、热更新保存）（`V-UI-09`）。

### Phase 4：工程清理、MCP 资源独立化与跨平台 CI 切换
- **交付内容**：
  1. 将 `mcp-app` 构建脚本独立迁入 `internal/mcpserver/ui/`，验证 Antigravity 侧边栏 MCP 面板功能正常；
  2. 彻底删除 `frontend/`、`wails/v3` 依赖、`build/android/`、`build/ios/` 及 NSIS WebView2 Bootstrapper；
  3. 更新 `Taskfile.yml` 与 `.github/workflows/build.yml`，跑通 Windows / macOS / Linux 三端自动化纯原生构建与测试。

### 最终总体验收核对表（Definition of Done）
- [ ] `go test -tags "ts_omit_logtail,..." ./internal/...` 核心单测 100% 通过，网关转发、主权守卫与自动故障转移零回归。
- [ ] Windows 实测总进程数 = `1`，常驻内存较旧版（`547.6 MB`）下降 **≥ 70%**，窗口静止时 CPU 占用 `0.0%`。
- [ ] Windows `100% / 125% / 150%` 缩放与 macOS Retina 下中英文混排清晰锐利，表单输入框支持中文输入法候选框跟随与 `Ctrl/Cmd + C/V/A/X`。
- [ ] **深色 / 浅色 / 跟随系统**三种主题模式切换零闪烁生效，浅色模式下所有文字、微边框、状态进度条与品牌火焰图标对比度清晰，系统切换日夜模式时自动同步。
- [ ] 二次双击 `embermesh.exe` 能准确唤醒已运行实例且不破坏 `cpa-config.yaml` 或 `tsnet` 连接态。
- [ ] `380×560` 完整面板与 `292×72` 迷你悬浮条在多显示器及屏幕边缘切换时不越界、不被任务栏遮挡。
- [ ] Antigravity IDE 侧边栏 `EmberMesh` MCP 面板（`panel.html`）仍可正常轮询与操控本地守护进程。
