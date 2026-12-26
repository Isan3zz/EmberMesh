# EmberMesh 迁移至 Viva (v0.7.1) 源码级工程实施计划（Implementation Plan）

> **文档版本**：v1.0  
> **更新日期**：2026-12-26  
> **配套需求文档**：[PRD_VIVA_MIGRATION.md](./PRD_VIVA_MIGRATION.md) · [TECH_SPEC.md](./TECH_SPEC.md)  
> **锁定框架版本**：`github.com/vivaui/viva v0.7.1`（已基于源码核验全部包路径、API 签名、线程模型与平台窗口行为）  
> **实施准则**：小步可编译、阶段可验证、核心零回归、支持无头 UI 单测（`viva/headless`）。

---

> [!NOTE]
> 本文中关于 `internal/mcpserver`、Antigravity 侧边栏插件与 MCP 面板构建链路的内容为历史记录：该能力已在 `refactor(mcp): remove Antigravity plugin, built-in MCP server, and JS toolchain` 中整体移除。

## 1. Viva v0.7.1 源码核验结论与关键技术映射

在动手编码前，已对 `github.com/vivaui/viva@v0.7.1` 真实源码完成逐包核查，现有 Wails v3 能力与 Viva 原生 API 的精确映射及平台补丁点如下：

| 业务需求能力 | 原 Wails v3 实现 | Viva v0.7.1 精确 API 与工程落地方案 |
| :--- | :--- | :--- |
| **单实例互斥与二次唤醒** | `application.SingleInstanceOptions` | **`github.com/vivaui/viva/app/singleinstance`**：在 `main()` 最顶部（初始化 `tsnet` 与 `CPA` 前）调用 `singleinstance.SingleInstanceWithOptions("io.embermesh.app", os.Args[1:], onLaunch, singleinstance.Options{AllowForeground: true})`。Windows 底层走 Named Pipe，macOS/Linux 走用户级 Unix Socket。 |
| **深色 / 浅色 / 跟随系统主题** | 仅硬编码暗色 CSS | **`gfx.DarkTheme()` / `gfx.LightTheme()` + `app.SystemAppearance()` + `app.WatchSystemAppearance(changed)` + `app.SetNativeAppearance(...)`**：通过修改绑定到 `ui.PageConfig{Theme: &m.theme}` 的 `gfx.Theme` 值结构并辅以扩展语义色表 `EmberPalette`，触发 `Invalidator.Invalidate()` 即可单帧无闪烁切换。 |
| **系统托盘动态图标与菜单** | `wailsApp.SystemTray` | **`application.AddStatusItem(app.StatusItemConfig{...})`**：<br>- PNG 转 RGBA：复用 `RenderTrayIconWithBadge` 后通过 **`app/iconpng.DecodeFit(pngBytes, 64)`** 解码为 `RGBA` 填充 `app.StatusIcon{Size, RGBA, Template}`；<br>- macOS 状态栏文字：调用 `tray.SetTitle(label)`；<br>- **线程安全红线**：`tray.SetIcon` / `SetTooltip` / `SetTitle` 必须在事件循环线程调用，后台协程统一经 **`application.Delivery().PostLatest(traySlot, fn)`** 合并投递。 |
| **无边框悬浮窗与拖拽移动** | `Frameless: true` + CSS `--wails-draggable: drag` | **`app.Config{WindowMode: app.WindowFrameless, D3D11LowMemoryUploads: true}`** + 顶栏/Mini HUD 容器声明 **`ui.Row()...MovesWindow()`**。`D3D11LowMemoryUploads: true` 可进一步压低 Windows D3D11 私有内存。 |
| **隐藏任务栏 / Dock 图标** | `HiddenOnTaskbar: true` / `ActivationPolicyAccessory` | **源码级必补平台补丁（已核验 Viva 内部实现）**：<br>1. **Windows**：Viva 的 `WindowFrameless` 默认创建 `WS_POPUP`（无 `WS_EX_TOOLWINDOW`），会在任务栏产生图标。需在 `platform_windows.go` 中通过纯 Go `user32.dll` (`CGO_ENABLED=0`) 为窗口句柄追加 `WS_EX_TOOLWINDOW (0x00000080)`；<br>2. **macOS**：Viva `darwin/native.m` 启动时写死了 `NSApplicationActivationPolicyRegular`。需在 `platform_darwin.go`（macOS 本就开启 `CGO_ENABLED=1`）窗口初始化后调用 `[NSApplication.sharedApplication setActivationPolicy:NSApplicationActivationPolicyAccessory]` 隐藏 Dock 图标。 |
| **窗口置顶、失焦隐藏与拦截关闭** | `SetAlwaysOnTop` / `AttachWindow` | - **置顶**：`window.SetAlwaysOnTop(pinned)`；<br>- **失焦自动收起**：在 `app.Config.OnDeactivate` 中判断 `if !m.pinned && !m.miniMode { window.Hide() }`；<br>- **防误关退出**：在 `app.Config.OnCloseRequest` 中不调用 `allow()`，改为执行 `window.Hide()`（因关闭最后一个窗口会结束 `RunApplication` 循环）；<br>- **静默启动 (`--silent`)**：`RunApplication` 要求启动回调至少打开 1 个窗口，故正常 `OpenWindow` 后立即在同一回调内调用 `window.Hide()`（Viva `visibilityGate` 在隐藏态自动跳过全部 Paint 与 GPU Present）。 |
| **双尺寸伸缩与防越界 (`380×560` ↔ `292×72`)** | `popover.SetSize` / `SetBounds` | **`window.SetSize(w, h)` + `window.SetPosition(x, y)` + `window.Frame()`**：在 `platform_{windows,darwin,linux}.go` 提供获取当前屏幕 `WorkArea` 的轻量函数，从 Mini 展开回 Full 或托盘锚定弹出时自动做 6px 边距内缩钳制。 |
| **剪贴板、打开浏览器与系统通知** | `navigator.clipboard` / `wailsApp.Browser.OpenURL` | **`app.SetClipboardText(s)`**、**`app.ClipboardText()`**、**`app.OpenURL(url)`**、**`app.SendNotification(app.Notification{...})`**。 |
| **UI 自动化测试** | 无前端组件测试 | **`github.com/vivaui/viva/headless`**：无需显示器与 GPU，直接在 `go test`（含 Linux CI）中驱动页面渲染、点击按钮、输入文本、切换深浅色并断言界面状态。 |

---

## 2. 目标代码结构与文件职责清单

```text
embermesh/
├── main.go                                   # [重写] 单实例抢占 -> 加载 Config -> 初始化 AppService -> 启动 Viva 事件循环
├── go.mod                                    # [更新] 新增 github.com/vivaui/viva v0.7.1，Phase 5 移除 wails/v3
├── Taskfile.yml                              # [简化] 纯 Go 构建、测试、打包与可选 build:mcp 任务
├── internal/
│   ├── config/
│   │   ├── config.go                         # [扩展] 新增 ThemeMode ("system" | "light" | "dark") 字段与校验
│   │   └── config_test.go                    # [扩展] 补充 ThemeMode 默认值与归一化测试
│   ├── app/
│   │   ├── service.go                        # [解耦] 移除 wails 导入；ServiceStartup/Shutdown -> Start/Shutdown；新增 SetThemeMode
│   │   ├── service_test.go                   # [更新] 适配 Start/Shutdown 签名
│   │   └── trayicon.go                       # [保留] RenderTrayIconWithBadge 五态色点生成
│   ├── ui/                                   # [新增] Viva GPU 原生桌面 UI 核心包
│   │   ├── controller.go                     # Application/Window/StatusItem 编排、Delivery.PostLatest 线程投递、坐标记忆
│   │   ├── state.go                          # UI 视图状态机（当前抽屉、折叠字典、Toast 定时消隐、OAuth 轮询协程、表单缓冲）
│   │   ├── theme.go                          # ThemeMode 解析、gfx.Theme (Compact) 定制与深/浅双套 EmberPalette 语义色表
│   │   ├── fonts.go                          # //go:embed Inter-Medium.ttf 字体注册与等宽数字辅助
│   │   ├── icons.go                          # 21 个矢量图标（原 19 个 + IconSun / IconMoon / IconAutoTheme）基于 gfx.Icon / Canvas
│   │   ├── widgets.go                        # 高频复用原子组件：三段式胶囊分段器、1px 微边框卡片、四色细进度条、图标按钮、Toast 条
│   │   ├── view_dashboard.go                 # 主面板：可拖拽顶栏、Hero 路由归属 + 流水展开、组网引导、路由选择、底部出借微调栏
│   │   ├── view_node_card.go                 # 算力节点卡片：链路状态、屏蔽/切换、Provider 与多 Pool 折叠进度条及倒计时
│   │   ├── view_mini.go                      # 292×72 迷你悬浮条 HUD 视图
│   │   ├── view_accounts.go                  # 二级视图 1：本机凭证扫描导入、2×2 OAuth 登录轮询、设备码、手动回调粘贴、已托管列表
│   │   ├── view_agents.go                    # 二级视图 2：Agent 配置代码片段预览、一键复制与自动写入
│   │   ├── view_network.go                   # 二级视图 3：外观三态选择 + 7 项网络/配对输入（含密码掩码与中文 IME）+ 跨协议兜底开关
│   │   ├── modal_compliance.go               # 首次切换远端/搭子节点的数据合规确认弹窗
│   │   ├── platform_windows.go               # purego/syscall: WS_EX_TOOLWINDOW 隐藏任务栏、鼠标所在显示器 WorkArea 查询
│   │   ├── platform_darwin.go                # cgo Cocoa: NSApplicationActivationPolicyAccessory 隐藏 Dock、NSScreen visibleFrame
│   │   ├── platform_linux.go                 # X11 _NET_WM_STATE_SKIP_TASKBAR 提示与屏幕边界兜底
│   │   └── ui_headless_test.go               # 基于 viva/headless 的无头交互单测（深浅主题切换、Mini 模式、抽屉导航、合规弹窗）
│   └── mcpserver/
│       ├── panel.html                        # [保留] Antigravity IDE 侧边栏单文件面板
│       └── ui/                               # [迁移] 原 frontend/mcp-app 迁入此处（仅保留极简 package.json + esbuild 脚本）
```

---

## 3. 核心模块详细设计方案

### 3.1 配置与业务层解耦（`internal/config` & `internal/app`）

1. **`config.ThemeMode` 定义（`internal/config/config.go`）**：
   ```go
   type ThemeMode string

   const (
       ThemeModeSystem ThemeMode = "system"
       ThemeModeLight  ThemeMode = "light"
       ThemeModeDark   ThemeMode = "dark"
   )
   ```
   - `Config` 新增 `ThemeMode ThemeMode`（`json:"theme_mode,omitempty"`）；
   - `Default()` 与 `Normalize()` 中，空值或非法值统一回退为 `ThemeModeSystem`（默认跟随操作系统深浅色）。
2. **`AppService` 去 Wails 化（`internal/app/service.go`）**：
   - 删除 `import "github.com/wailsapp/wails/v3/pkg/application"`；
   - `ServiceStartup(ctx context.Context, _ application.ServiceOptions) error` -> `Start(ctx context.Context) error`；
   - `ServiceShutdown() error` -> `Shutdown() error`；
   - `MeshSnapshot` 新增 `ThemeMode string` 字段；新增 `SetThemeMode(mode string) error` 方法（校验、持久化 `config.json` 并触发 `emitMeshSnapshot()`）；
   - `RuntimeHooks` 补齐强类型通知钩子（保留 `Emit` 兼容测试，同时提供直接回调避免反射/类型断言混乱）：
     - `OnSnapshot func(snap *MeshSnapshot)`
     - `OnFailover func(ev quota.FailoverEvent)`
     - `OnLoginURL func(url string)`
     - `OnThemeChanged func(mode config.ThemeMode)`

### 3.2 深浅双主题引擎（`internal/ui/theme.go`）

采用 **“Viva 标准 `gfx.Theme` 基底 + `EmberPalette` 业务扩展色板”** 双层结构：

1. **模式解析逻辑**：
   - 当 `cfg.ThemeMode == ThemeModeLight` -> `isDark = false`，调用 `app.SetNativeAppearance(app.AppearanceLight)`；
   - 当 `cfg.ThemeMode == ThemeModeDark` -> `isDark = true`，调用 `app.SetNativeAppearance(app.AppearanceDark)`；
   - 当 `cfg.ThemeMode == ThemeModeSystem` -> 调用 `app.SetNativeAppearance(app.AppearanceUnknown)`，读取 `sys := app.SystemAppearance()`；若 `sys == app.AppearanceLight` 则 `isDark = false`，否则（`AppearanceDark` 或 `AppearanceUnknown`）默认 `isDark = true`。
2. **Viva `gfx.Theme` 紧凑密度定制**：
   - 基于 `gfx.DarkTheme().WithDensity(gfx.DensityCompact)` 与 `gfx.LightTheme().WithDensity(gfx.DensityCompact)`；
   - 覆写 `Background`（暗 `#09090B` / 亮 `#FAFAFA`）、`Card`（暗 `#121215` / 亮 `#FFFFFF`）、`Border`（暗 `RGBA(255,255,255,0.07)` / 亮 `RGBA(24,24,27,0.09)`）、`Primary`（暗 `#F4F4F5` / 亮 `#18181B`）；
   - **零闲置动画保证**：将 `Theme.Transition` 设为极短即时过渡或尊重 `app.ReduceMotion()`，静止后 0 帧唤醒。
3. **系统主题热监听**：
   - 窗口启动时注册 `stopWatch := app.WatchSystemAppearance(func() { controller.recomputeTheme(); invalidator.Invalidate() })`，在 `OnClosed` 时调用 `stopWatch()` 释放。

### 3.3 线程模型与零阻塞交互规范（`internal/ui/controller.go`）

> [!WARNING]
> **UI 线程铁律（防止卡帧与竞态）**：
> 1. Viva 的 `Paint` / `View` 函数与点击回调均运行在原生窗口主线程，**严禁在点击回调中同步阻塞调用耗时网络接口**（如 `RefreshMesh` 10s Ping、`StartTailscaleLogin`、`StartProviderOAuth`、`PollProviderOAuth`、`SyncLocalCredentials`）。
> 2. 所有耗时 `AppService` 调用一律放入后台 `go func()` 执行，拿到结果后通过 **`application.Delivery().Post(func() { ... })`** 回到 UI 线程更新 `state`（这会自动触发一次干净重绘）。
> 3. 高频快照推送（`OnSnapshot`）与托盘刷新（`UpdateTray`）分别使用 `Delivery.NewLatest()` 槽位 + **`Delivery.PostLatest(slot, fn)`**，确保突发并发推理时不会在事件队列堆积旧快照。

### 3.4 窗口锚定、拖拽与平台原生补丁（`internal/ui/platform_*.go`）

1. **托盘点击与位置计算**：
   - 首次呼出或点击右键菜单 `重置窗口位置`：
     - 若点击来自托盘 `StatusClick` 且携带有效 `click.Anchor`，或通过平台 API 获取当前鼠标/托盘所在显示器的 `WorkArea`：
     - Windows（任务栏常在底部）：窗口定位在托盘图标正上方居中、距任务栏边缘 `6px`；若任务栏在顶部/左右侧则自动贴近对应内侧边缘；
     - macOS（菜单栏在顶部）：窗口定位在菜单栏图标正下方居中、距顶栏 `5px`；
   - 用户拖拽顶栏或 Mini HUD 后：`OnFrameChange` 记录最新 `userMovedOrigin`，后续左键单击托盘切换 `Hide()` / `Show()` 时保持用户放置的坐标，不再强制拉回托盘角。
   - **防止失焦与托盘左键重入冲突**：记录 `OnDeactivate` 自动隐藏的时间戳 `lastAutoHideAt`；若 `StatusItemConfig.OnClick` 在 `lastAutoHideAt` 后 `200ms` 内触发（用户本意是点托盘收起面板，但按下瞬间先触发了窗口失焦隐藏），则忽略本次打开请求，与原 Wails `WindowDebounce(200ms)` 体验完全一致。
2. **Windows 无任务栏补丁（`platform_windows.go`，纯 Go `CGO_ENABLED=0`）**：
   - 调用 `golang.org/x/sys/windows` 加载 `user32.dll`：`GetWindowLongPtrW` / `SetWindowLongPtrW` 为当前进程创建的 Viva 窗口追加 `WS_EX_TOOLWINDOW (0x00000080)` 并清除 `WS_EX_APPWINDOW`，调用 `SetWindowPos(..., SWP_FRAMECHANGED|SWP_NOMOVE|SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE)` 生效。
3. **macOS 隐藏 Dock 补丁（`platform_darwin.go`，`CGO_ENABLED=1`）**：
   - 6 行 Objective-C 封装 `embermeshSetAccessoryPolicy()`，在 `RunApplication` 启动回调首行将 `NSApp` 设为 `NSApplicationActivationPolicyAccessory`。

---

## 4. 分阶段实施步骤与验证关卡（Step-by-Step Execution Plan）

为保证每一步都可独立编译、独立回滚、独立验收，整体工程拆分为 **6 个有序实施阶段（Step 0 ~ Step 5）**：

```mermaid
flowchart LR
    S0["Step 0\n配置扩展与 AppService 解耦"] --> S1["Step 1\nViva 宿主骨架 · 托盘与平台窗口"]
    S1 --> S2["Step 2\n深浅双主题 · 字体与矢量图标库"]
    S2 --> S3["Step 3\n主看板 · NodeCard · Mini HUD"]
    S3 --> S4["Step 4\n三大二级视图与合规确认弹窗"]
    S4 --> S5["Step 5\nMCP 独立归档 · 卸载 Wails · CI 切换"]
```

---

### Step 0：新增 `ThemeMode` 配置并解耦 `AppService` 对 Wails 的依赖
- **涉及文件**：
  - 修改 `internal/config/config.go`、`internal/config/config_test.go`
  - 修改 `internal/app/service.go`、`internal/app/service_test.go`
  - 修改 `go.mod`（执行 `go get github.com/vivaui/viva@v0.7.1`，暂不删 Wails 以便对比）
- **具体任务**：
  1. 在 `config.Config` 中增加 `ThemeMode`（`system` / `light` / `dark`，默认 `system`）及 `Normalize()` 归一化单测；
  2. 将 `AppService.ServiceStartup` / `ServiceShutdown` 改为无第三方依赖的 `Start(ctx)` / `Shutdown()`，新增 `SetThemeMode(mode string) error` 并在 `MeshSnapshot` 中输出 `theme_mode`；
  3. 扩展 `RuntimeHooks` 支持直接挂载强类型快照与事件回调。
- **阶段验证关卡**：
  - 运行 `go test -v -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./internal/...` 全部通过。

---

### Step 1：搭建 Viva 单实例宿主、五态系统托盘与双尺寸无边框窗口（止血验证）
- **涉及文件**：
  - 新增 `internal/ui/controller.go`、`internal/ui/state.go`
  - 新增 `internal/ui/platform_windows.go`、`internal/ui/platform_darwin.go`、`internal/ui/platform_linux.go`
  - 重写 `main.go`（接入 `singleinstance` + `AppService` + `ui.Run`）
- **具体任务**：
  1. 在 `main.go` 首行接入 `singleinstance.SingleInstanceWithOptions("io.embermesh.app", ...)`，验证二次启动立即唤醒主实例并退出；
  2. 集成 `application.AddStatusItem` + `iconpng.DecodeFit` + `RenderTrayIconWithBadge`，绑定右键菜单（`打开面板` / `重置窗口位置` / `退出 EmberMesh`）与左键 200ms 防抖切换；
  3. 打开 `app.WindowFrameless`（`380×560`，开启 `D3D11LowMemoryUploads: true`），挂载 `platform_*` 任务栏/Dock 隐藏补丁、`SetAlwaysOnTop`、失焦自动隐藏、`--silent` 启动即隐藏及 `380×560` ↔ `292×72` 防越界切换。
- **阶段验证关卡（内存与进程实测）**：
  - 编译运行 `embermesh.exe`，任务管理器验证 **仅 1 个进程、0 个 `msedgewebview2.exe`**，Working Set **≤ 155 MB**，静止时 CPU 为 **0.0%**。

---

### Step 2：深浅双主题引擎、内嵌字体与 21 个矢量图标库
- **涉及文件**：
  - 新增 `internal/ui/theme.go`、`internal/ui/fonts.go`、`internal/ui/icons.go`、`internal/ui/widgets.go`
  - 将 `frontend/public/Inter-Medium.ttf` 拷贝至 `internal/ui/assets/Inter-Medium.ttf` 进行 `//go:embed`
- **具体任务**：
  1. 实现 `EmberTheme`（封装 `gfx.Theme` + 深/浅双套 `EmberPalette`），打通 `app.SystemAppearance()` 与 `app.WatchSystemAppearance` 实时响应系统明暗切换；
  2. 使用 Viva `gfx.Icon` / `gfx.Canvas` 矢量路径与缓存实现全部 21 个图标（含根据深/浅色自适应左翼钛灰/亮银渐变的 `IconBrandMark`，以及新增的 `IconSun` / `IconMoon` / `IconThemeAuto`）；
  3. 封装通用高颜值基础控件 `SegmentedChoice`（三段胶囊开关）、`SurfaceCard`（1px 微边框圆角卡片）、`QuotaBar`（3.5px 四色进度条）、`IconButton`（带 Tooltip 与激活态底色）、`BannerToast`。
- **阶段验证关卡**：
  - 编写无头渲染测试验证 Light / Dark 两种主题切换不 panic、所有 Token 非透明零值。

---

### Step 3：主控制面板、`NodeCard` 与 `292×72` 迷你悬浮条 1:1 实现
- **涉及文件**：
  - 新增 `internal/ui/view_dashboard.go`、`internal/ui/view_node_card.go`、`internal/ui/view_mini.go`、`internal/ui/modal_compliance.go`
- **具体任务**：
  1. **顶栏（`V-UI-01`）**：`MovesWindow()` 拖拽区、点击复制网关 `/v1` 地址（`app.SetClipboardText` + 1.6s 反馈）、接入按钮、凭证/防休眠/主题切换/网络设置/Mini 模式/置顶/收起 8 个快捷控件；
  2. **Hero 路由归属与流水（`V-UI-02` & `V-UI-03`）**：四色状态圆点、`推理中` 胶囊、会话本机/远端计数、可展开滚动的最近 15 条归属流水、Tailscale 组网引导条、6 秒自动消隐的故障转移 Toast（`application.PostAfter`）；
  3. **路由策略与 `NodeCard` 列表（`V-UI-04`）**：三档路由热切、主动刷新 Ping 测速、节点卡片（设备图标、P2P/DERP 延迟、对端出借策略、搭子屏蔽/恢复、Provider 与多 Pool 独立折叠展开、4 列对齐进度条与重置倒计时）；
  4. **底部主权出借栏（`V-UI-05`）**：三档出借模式、可展开 3 列数值微调输入框（5h 保留% / 临期分钟 / 并发上限）、在途借用实时提示与一键 `断开`（`KillBorrowedStreams`）；
  5. **Mini HUD（`V-UI-06`）与合规弹窗（`V-UI-10`）**：`292×72` 双行全拖拽悬浮条，以及首次切换外部节点时的半透明遮罩保密确认弹窗。
- **阶段验证关卡**：
  - 在深色与浅色模式下分别实测路由切换、渠道折叠、Mini HUD 变形贴边回弹及外部节点合规确认流程。

---

### Step 4：三大二级视图与中文输入法 / 表单闭环
- **涉及文件**：
  - 新增 `internal/ui/view_accounts.go`、`internal/ui/view_agents.go`、`internal/ui/view_network.go`
  - 新增 `internal/ui/ui_headless_test.go`
- **具体任务**：
  1. **订阅凭证视图（`AccountsView`）**：本机 Antigravity / Codex / Claude Code 已登录账号自动扫描与一键导入；4 大渠道 OAuth 发起与后台 1s `PollProviderOAuth` 协程（退出视图或完成授权即刻销毁协程）；GitHub Copilot 设备验证码高亮卡片与复制；手动回调 URL 粘贴提交框；已托管凭证列表与“零落盘无号模式”空状态提示；
  2. **Agent 接入视图（`AgentConfigView`）**：等宽多行配置预览框、一键复制片段与一键自动写入本地 CLI 配置文件；
  3. **网络与配对视图（`NetworkView`）**：顶部 `跟随系统 / 浅色 / 深色` 三段外观选择器 + 7 个表单输入框（`Tailscale AuthKey` 启用密码遮罩，其余支持等宽与中文 IME 光标输入、`Ctrl/Cmd+V` 粘贴）+ 配对密钥一键生成并复制 + 跨协议兜底 `ui.Switch` + 热更新保存；
  4. **Headless 自动化单测**：基于 `github.com/vivaui/viva/headless` 编写 UI 回归单测，覆盖主题切换、路由点击、合规确认拦截、二级视图进出与表单编辑。
- **阶段验证关卡**：
  - Windows 中文输入法在“节点备注名”输入框光标处正常候选上屏；OAuth 登录与 Agent 一键写入全链路联调通过；`go test ./internal/ui/...` 无头测试全绿。

---

### Step 5：MCP 面板独立归档、卸载 Wails/React 冗余栈与 CI/打包收尾
- **涉及文件**：
  - 迁移 `frontend/mcp-app/main.ts` 与 `frontend/scripts/build-mcp-app.mjs` -> `internal/mcpserver/ui/`
  - 删除 `frontend/`、`build/android/`、`build/ios/`、`build/config.yml`
  - 修改 `go.mod` / `go.sum`（`go mod tidy` 彻底移除 `github.com/wailsapp/wails/v3`）
  - 修改 `Taskfile.yml`、`build/windows/Taskfile.yml`、`build/windows/nsis/project.nsi`、`build/darwin/Info.plist`（添加 `LSUIElement`）、`.github/workflows/build.yml`
  - 更新 `README.md` 与 `docs/TECH_SPEC.md` 构建说明
- **具体任务**：
  1. 将 MCP 侧边栏构建脚本独立归档，校验 `internal/mcpserver/panel.html` 与 `integrations/antigravity/panel.html` 字节一致且 `internal/mcpserver` 单测全过；
  2. 移除全部 Wails / React / Vite / Tailwind 依赖与移动端冗余目录；
  3. Windows 构建改用纯 Go 资源工具嵌入 `build/windows/icon.ico` 与 Per-Monitor DPI V2 Manifest，NSIS 脚本删除 `WebView2 Bootstrapper`；
  4. 更新 `.github/workflows/build.yml`：移除 Node/pnpm/wails3 与 Linux `libwebkitgtk-6.0-dev` 步骤，改为纯 Go 三端极速构建（Windows `CGO_ENABLED=0`、Linux `CGO_ENABLED=0` + XCB/Pango/Cairo 头、macOS `CGO_ENABLED=1`）。
- **最终准出关卡**：
  - 全仓 `Select-String "wails"` 零残留；
  - 纯 Go 环境（无 `node_modules`）一条 `go build -tags "ts_omit_logtail,..." -ldflags="-w -s -H windowsgui"` 直接产出独立可运行单文件 `embermesh.exe`；
  - 逐项勾选 [PRD_VIVA_MIGRATION.md §8](./PRD_VIVA_MIGRATION.md) 全部验收清单。
