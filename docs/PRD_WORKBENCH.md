# 产品需求文档（PRD）：EmberMesh Studio（多 Agent 算力工作台与一核双形态架构）

> **文档版本**：v1.6（审阅修订：清理已移除的 AGY/MCP 残留；统一托盘与工作台四色节点语义 `SkyDot`；收敛「指定节点 + 可选自动转移」与「临期优先」路由语义及 `manual` 离线防静默回落本机；明确 Worktree 基线分支→派生工作分支、空 `git init` 默认 Direct、云同步目录规避及双进程/单进程内存口径；v1.5：直达式新对话页与按项目分组会话列；v1.4：统一节点×模型×额度选择器与节点别名）  
> **更新日期**：2026-12-26  
> **关联文档**：[PRD.md](./PRD.md) · [TECH_SPEC.md](./TECH_SPEC.md) · [PRD_VIVA_MIGRATION.md](./PRD_VIVA_MIGRATION.md) · [PLAN_VIVA_MIGRATION.md](./PLAN_VIVA_MIGRATION.md) · [TECH_SPEC_WORKBENCH.md](./TECH_SPEC_WORKBENCH.md) · [交互原型](./embermesh-studio-prototype.html)  
> **核心定位**：在完整保留原有“右下角托盘极简小进程（简单模式）”的前提下，同仓扩展一款**零云端账号、零遥测、专为开发者搭子攒算力池而生**的轻量级多 Agent 并发编程工作台——**EmberMesh Studio**。

---

## 1. 产品背景与“一核双形态”定位

### 1.1 为什么从“置顶悬浮窗”演进到“双形态共存”？
EmberMesh v0.1 通过系统托盘面板与 `292×72` 迷你置顶悬浮窗（Mini HUD）解决了“不污染 Prompt Cache 前提下查看本机/远端额度归属”的基础问题，但在高频重度编码场景下暴露出两个结构性体验瓶颈：
1. **悬浮窗的“外挂割裂感”**：置顶小条始终漂浮在 IDE 或终端之上，遮挡代码/按钮且切屏后位置错位，操作路径与对话上下文割裂。
2. **整机全局路由的粒度局限**：当外部 CLI/桌面端（Codex、Claude Code 等）共享同一个全局本地网关入口 `http://127.0.0.1:17890` 时，用户在托盘切换节点会影响整台电脑上的所有终端会话，无法做到**“线程 A 用家里主力机 Claude Max 搞主线重构，线程 B 同时烧搭子即将重置的 Codex 临期额度跑测试”**。

与此同时，单纯要求所有用户放弃现有工具（如原版 Codex 桌面端、Antigravity、Cursor）也不可行——特别是**家里主力机（7×24 纯出借端）**或**只想点开托盘切一下机器就回到原工具的用户**，只需要一个极致轻量的后台托盘进程。

因此，EmberMesh 确立 **“同一套纯 Go P2P 算力内核 + 两种按需启用的客户端形态”** 的产品架构：

| 形态名称 | 产物定位 | 典型使用场景 | 资源与形态特征 |
| :--- | :--- | :--- | :--- |
| **简单模式：`embermesh-node`**<br>（安装包保留 `embermesh.exe` 兼容入口） | 现有右下角系统托盘小进程（支持 `--silent` / `--headless` 无头模式） | 1. 家里主力机 7×24 常驻出借额度<br>2. 习惯留在原版 Codex / Antigravity / Claude Code / Cursor 中工作，仅需点开托盘切一下目标节点 | 纯 Go 单二进制（配合 Viva 迁移做到 0 WebView，常驻内存 ~120~145 MB），零安装即用 |
| **工作台模式：`embermesh-studio`** | 纯 Go GPU 原生多 Agent 算力工作台（Coding Workbench） | 1. 多开 Git Worktree 并行驱动多个第三方 Agent<br>2. 希望直接在对话输入框底部看 5h 余量条、倒计时并按会话独立选算力节点<br>3. 摆脱悬浮窗，在一站式界面内审阅 Diff、运行内置终端并随时切回外部编辑器 | **100% 纯 Go + `vivaui/viva v0.7.1` GPU 原生渲染**（零 WebView2 / 零 Electron / 零 Node.js）；与简单模式共用 `internal/ui` 组件与主题，**附着模式内存 ≤ 140 MB**（单体内嵌模式 ≤ 240 MB） |

### 1.2 严格的克制边界（做什么 vs 绝不做什么）

汲取开源社区同类多 Agent 工作台（如 `Cindy` 走向超级全家桶导致体量膨胀、强绑官方闭源云服务，以及 `T3 Code` 坚持聚焦开发者工作流的经验），EmberMesh Studio 划定清晰的产品红线：

| ✅ 核心聚焦（Must Build） | ❌ 明确不做（Explicit Non-Goals） |
| :--- | :--- |
| **Git Worktree 多线程并发**：按任务隔离分支与工作目录，多 Agent 并行改代码互不污染 | **不做传统重型代码编辑器**：不 Fork VS Code、不内置 LSP 引擎与插件市场；重度手写代码一键 `Open in VS Code / Cursor / Zed / Goland` |
| **原生驱动第三方 Agent**：最左侧窄栏按已接入 Agent（Claude Code / Codex / Antigravity / 自定义 ACP）分区切换，线程原生绑定单一 Agent，零魔改、零跨会话转换负担 | **不强绑官方云账号与中心服务器**：坚持 100% 零自建服务端、零云端对话同步、零商业统计遥测（`tsnet` / Headscale 纯去中心化）；不做跨 Agent 中途有损会话转换 |
| **输入框级算力池调度**：实时 5h 余量条、重置倒计时、会话级独立选机器 / `🔥 Smart Burn`、429 跨机无缝续跑、本机主权留底与一键掐断 | **不做非编程泛化杂项**：不做手机远程桌面、不做微信/飞书/钉钉客服机器人、不做 Office/PPT 生成、不做拟人化电子伙伴养成 |
| **Diff 审查与内置终端**：线程级 Git Diff 审阅、Hunk 回滚、快捷提交与跨平台内置 PTY 终端 | **不破坏简单模式体验**：工作台绝不篡改 `~/.codex/config.toml`、`~/.claude/settings.json` 或 `~/.gemini/antigravity-cli/settings.json` 的全局配置，与托盘小进程和平共存 |

---

## 2. 核心用户场景与体验闭环（User Journeys）

### 场景 1：多开 Worktree 并行开发，按会话“分流借额度”
1. 开发者在办公电脑打开 **EmberMesh Studio**，点击左侧会话列的 `+ 新建项目` 导入本地 Git 仓库 `embermesh`（或新建本地项目目录）。
2. 在最左侧 Agent 窄栏选中 **Claude Code**，点击左侧 `+ 新建对话` **直接打开一个新对话页**；在对话页上方选择已建立的项目 `embermesh` 与已有基线分支 `main`（默认隔离 Worktree 模式），在输入框底部的算力胶囊中选定 `Home-PC (Claude · 5h余 82%)`，发出首条指令后自动基于 `main` 创建同盘隔离 Worktree 与工作分支（如 `ember/auth-refactor-9f2a`）并归入左侧 `embermesh` 项目分组，成为 **线程 A**。
3. 点击最左侧 Agent 窄栏切换至 **Codex**，同样点击 `+ 新建对话` 进入新对话页，在顶部选择 `embermesh` 与已有基线分支 `main`，在输入框底部选定 `临期优先 (Smart Burn)`——网关自动探测到搭子 `Partner-Alex` 的 Codex 5h 窗口还剩 `34m` 重置且剩余 `61%`，自动将 **线程 B（Worktree：`ember/unit-tests-4b1c`）** 流量路由过去。
4. 两个线程在各自 Agent 分区下的项目分组中互不阻塞并行跑代码（切回 Claude 时，左侧 Codex 图标右上角显示微弱呼吸点提示后台仍在推理），每条 AI 回复底部原生附带一行零污染归属脚标：`Home-PC · claude-sonnet-4-6 · 6 reqs · 14.2s · 5h余 74%`。

### 场景 2：对话中途“无重启热切算力节点”
1. 开发者在线程 A 与 Claude Code 聊了 8 轮，此时发现 `Home-PC` 剩余额度降到了 `22%`，而另一台机器有即将过期的闲置额度。
2. 开发者直接点击输入框底部的算力胶囊，将当前会话的算力源从 `Home-PC` 切为 `🔥 Smart Burn`（或直接指定另一台自有机）。
3. **不重启 Claude Code 进程、不丢失当前对话上下文**，下一轮发消息瞬间无感走新节点继续推理。

### 场景 3：429 限流 / 对端锁死时的“无感跨机续跑”
1. 线程 B 正借用搭子机执行多步工具调用；中途搭子坐回电脑前把出借策略切成了 `🔒 锁定`，或上游返回 `429 Rate Limit`。
2. 当线程策略为 `自动转移` 或 `🔥 Smart Burn` 时，EmberMesh 本地网关通过 ≤32MB 有界缓冲在首字节前自动切换到次优可用节点（如本机或另一台自有机）。
3. 对话时间线内嵌一条轻量系统提示卡片（不注入给模型上下文）：`已从 Partner-Alex 自动转移至 Home-PC（原因：对端已锁定出借）`，Agent 任务不中断直接跑完。

### 场景 4：双向无感协同——关掉工作台，托盘小进程继续 7×24 稳稳出借
1. **正向附着**：开发者在主力机上常驻 **简单模式托盘（`embermesh-node`）** 对外保留 15% 留底出借；临时想写代码时打开 **EmberMesh Studio**，Studio 检测到本机已有托盘进程，**自动附着（Attach）**到现有网格与 `:17890` 网关，无需重复登录 Tailscale 或争抢端口。
2. **反向待命接管（单文件兜底）**：若开发者未安装托盘进程、仅拷贝并单开了 **EmberMesh Studio** 单二进制，Studio 抢占内核互斥锁 `kernel.lock` 进入进程内 `Embed` 模式。期间若用户又启动了 `embermesh-node`，托盘检测到 `kernel.lock` 已被占用后保持轻量待命态（绝不冲撞 `tsnet` 或覆写 `cpa-config.yaml`），并在 Studio 关窗释放锁后自动初始化内核接手后台出借（仅 `Embed` 模式下关窗且存在在途外部借用流时弹窗提醒 1~3 s 交接中断；常规 `Attach` 模式下关窗零提示、零中断）。
3. 写完代码直接关闭 Studio 窗口，释放全部工作台画布与子进程资源，右下角托盘小进程纹丝不动，外部借用流不断线。

---

## 3. 工作台信息架构与界面设计规范

### 3.1 最左侧 Agent 窄栏 + 三栏主工作区 + 底部可折叠终端布局（默认窗口 `1280×800`，最小 `960×640`）

```text
+--------------------------------------------------------------------------------------------------------+
| [🔥 EmberMesh]  Claude Code                                  [● Mesh · 4节点 · 11ms]  [● 出借:留15% 1/2] |
+----+---------------------+----------------------------------------------------+------------------------+
| C  | [+ 新建对话]        | [📁 embermesh ▾] [⎇ 基线:main ▾] [Worktree] [IDE]  |  变更 4  +168 -26      |
| ●X | [+ 新建项目]        +----------------------------------------------------+  [未提交 ▾] [Uni|Split]|
| A  | ─────────────────── |  [User] 重构 internal/cpa/oauth.go 的刷新锁并补单测 |------------------------+
| ── | ▼ embermesh     [+] |                                                    |  M internal/cpa/oauth..|
| +  |   ● feat/auth-ref.. |  [Claude Code]                                     |    +42  -18            |
|    |     Home-PC     74% |  ▸ 已思考 2.1s                                     |  A internal/cpa/oauth_t|
|    |   ● feat/win-dacl.. |  ● Read  internal/cpa/oauth.go             84 ms   |    +96                 |
|    |     Work-Laptop 46% |  ● Edit  internal/cpa/oauth.go           +42 -18   +------------------------+
|    |                     |                                                    |  @@ -64,14 +64,22 @@   |
|    | ▼ other-repo    [+] |  已完成 OAuth 刷新锁重构，并新增并发单测...         |  - m.mu.Lock()         |
|    |   ○ fix/login-bug   |  ────────────────────────────────────────────────  |  + ch := sfGroup.Do... |
|    |     本机        88% |  ● Home-PC · claude-sonnet-4-6 · 6 reqs · 5h余 74% |                        |
|    |                     |                                                    |                        |
|    |                     |  ┌──────────────────────────────────────────────┐  |                        |
|    |                     |  │ 描述你的改动，或输入 @ 引用 Worktree 文件...  │  |                        |
|    |                     |  │ [● em-home / sonnet-4-6 │ ████ 74% 1h12m ▾]  │  |                        |
|    |                     |  │ [逐次询问] [@]                   [自动转移] [↑]│  |  [提交说明...]  [提交] |
| ☀  | ─────────────────── +----------------------------------------------------+                        |
| ⚙  | ● :17890    3 会话  |  >_ pwsh · feat/auth-refactor [+]   [~term 已注入] |                        |
|    |                     |  ❯ go test -v -race ./internal/cpa/...             |                        |
+----+---------------------+----------------------------------------------------+------------------------+
```

* **最左侧窄 Agent 导航栏（`52px` 固定宽度）**：垂直陈列已接入的原生 Agent 图标（Claude Code / Codex / Antigravity）及 `+` 自定义 ACP 入口，底部收纳主题切换与设置。点击切换 Agent 时，侧栏各项目下的会话列表、输入框可选模型与算力池自动联动切换至该 Agent 及其专属额度渠道（与 EmberMesh 三大主力订阅池 Claude / Codex / Google Antigravity 一一对齐）；当非当前激活 Agent 后台仍有线程正在推理时，图标右上角亮起微弱呼吸点提示。
* **左侧按项目划分的会话列**：顶部常驻 **`+ 新建对话`** 与 **`+ 新建项目`** 两个一级入口；下方以**已建立的项目**为一级分组折叠展示当前 Agent 下的全部会话（新建或导入的项目即使尚无会话也保留分组展示，分组右侧悬停提供快捷 `[+]` 直接以该项目新建对话）。
* **直达式新对话页 + 页顶项目/分支选择器**：点击 `+ 新建对话` **不弹出模态表单**，而是直接在中间区域打开一个全新对话页面（草稿态）；页面上方直接提供 **「已建立的项目」下拉框**（默认选中当前/最近项目，列表底部提供快捷 `+ 新建项目`）、**「已有分支」下拉框**（实时列出所选项目的现有分支）以及工作区模式切换（`隔离 Worktree` / `直接工作区`）。首条消息发送前可自由切换项目与分支且零磁盘副作用；发送首条消息后按选定项目与分支完成工作区物化并自动归入左侧对应项目分组。

### 3.2 对话输入框底部「统一节点 × 模型 × 额度选择器」（核心辨识度组件）
将原先拆分的“模型下拉框”与“算力节点选择器”合二为一，在输入框底部收敛为一颗高密度、克制沉稳的原生硬件风遥测胶囊（左侧放统一选择器、权限策略与 `@` 引用，右侧放自动转移状态与发送键，遵循现有暗/浅/跟随系统三态语义色系）：
1. **统一「节点 / 模型 / 额度」胶囊（点击弹出按机器分组的选择浮层）**：
   * 胶囊内联展示：与简单模式托盘 100% 一致的四色语义圆点（🟢 本机 / 🔵 自有远端机 `SkyDot` / 🟣 搭子机 `VioletDot` / 🔥 临期优先 `Amber/Orange`）+ **节点别名 / 模型名**（如 `em-home / claude-sonnet-4-6` 或 `临期 · em-alex / gpt-5.3-codex`）+ **3px 细 5h 进度条、百分比与重置倒计时**（`≤1h` 琥珀色提示临期，`≤15%` 玫红预警）；
   * 点击展开 **按机器分组的节点与模型浮层**：
     * 顶部放置 **`临期优先 (Smart Burn)`** 模式卡片与 **`自动转移 (Failover)`** 开关，语义清晰无歧义：
       - 点选下方某台具体机器与模型时：若开启 `自动转移`（默认开启）则映射为 **`failover`（优先该节点，429/锁机/离线时自动转移至其他已授权节点）**；若关闭 `自动转移` 则映射为 **`manual`（严格锁定该节点，目标离线或不可用时明确报错 `503`，绝不静默回退偷烧本机额度）**；
       - 点选 `临期优先 (Smart Burn)` 时：自动在所有已授权可用节点中优先燃烧最快重置的活跃窗口并天然包含跨机故障转移（此时 `自动转移` 固定为已包含状态，避免互斥开关歧义）；
     * 下方按机器分组列出 **`本机`**、**`em-xx`**（自有远端 / 搭子机），每组头部展示延迟、5h 进度条、重置倒计时、出借状态标签（`留15%`、`仅临期`、`待确认`），并支持**悬停点击重命名机器别名**（全端同步）；
     * 每台机器下方直接列出**该机器当前 Agent 渠道下实际可用的模型列表、订阅档位标签（如 `Max` / `Pro` / `Plus` / `Ultra`）及所属渠道或子池余量百分比**（兼容共享 5h 池与 Antigravity `gemini` / `claude_gpt` 分池额度），**点击一次即可同时选定目标机器与模型**。
2. **本机主权留底与一键掐断（顶栏常驻微胶囊）**：
   * 顶栏右侧常驻 `🛡️ 本机出借：锁定 / 留15% / 仅临期` 状态胶囊；
   * 当有外部搭子正在借用本机额度时，胶囊亮起青色呼吸点显示 `⚡ 借出中 (1/2)`，点击展开微抽屉即可直接调整保留百分比、临期分钟数、并发上限，或点击 **`一键断开`** 立即终止所有外部借用流（复用 `KillBorrowedStreams`）。
3. **回复气泡零污染回合聚合归属脚标**：
   * 每轮 Agent 推理（含单 Turn 内多步工具调用循环）结束后，基于网关回传的真实出站归属事件做**回合级聚合**（零上下文注入，不影响 Prompt Cache），在回复气泡最底部渲染一行弱对比度元数据：`⚡ Home-PC · claude-sonnet-4-6 · 6次请求 · 14.2s · 5h余 74%`（若回合中途热切节点或发生跨机故障转移，显示 `↳ Partner-Alex → Home-PC` 轨迹徽标）。

---

## 4. 功能需求明细

### 4.1 一核双形态协作与生命周期（`S-CORE-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-CORE-01** | 纯 Go 同仓双产物解耦与原生窗口区分 | **P0** | 仓库完全采用 **纯 Go + `vivaui/viva v0.7.1`** 单技术栈（零 Wails / WebView2 / Node.js 前端构建链），构建 `embermesh-node`（托盘小进程，Windows 发行包同步保留 `embermesh.exe` 兼容入口以平滑衔接既有开机自启快捷方式）与 `embermesh-studio`（原生 GPU 工作台，采用标准桌面窗口 `WindowCustomTitlebar` + 独立 macOS `Info-studio.plist` 不设 `LSUIElement`，正常显示在任务栏、macOS Dock、`Alt+Tab` 并支持系统窗口最大化与分屏贴靠，**严禁套用托盘专属隐藏任务栏/Dock 补丁**）；两者通过统一抽象接口 `ui.MeshController` 共享 `internal/ui` 视觉组件。 |
| **S-CORE-02** | Attach-or-Embed 自动协同与内核锁 | **P0** | 通过兼容旧版的托盘单实例锁（`io.embermesh.app`，确保 v0.1 升级时能唤醒/互斥旧版进程）、Studio 独立单实例锁（`io.embermesh.studio`）与内核文件锁 `<AppDataDir>/kernel.lock` 实现零冲突协同：<br>1. **附着模式（Attach，默认常态）**：Studio 启动时若检测到 `embermesh-node` 存活且本地控制令牌校验通过（或同目录存在 `embermesh-node` / `embermesh.exe` 可静默拉起 `--silent`），直接通过回环 HTTP + SSE 订阅快照与会话路由控制，关闭 Studio 不影响托盘；<br>2. **单体内嵌模式（Embed，单二进制兜底）**：若仅有 Studio 单文件且无托盘进程，Studio 抢占 `kernel.lock` 在进程内启动 `AppService`（仅该模式下关窗且有在途外部借用流时提示交接中断）；此时若 `embermesh-node` 后启动，检测到 `kernel.lock` 被占用则进入轻量托盘待命态（**严禁覆盖 `cpa-config.yaml` 或争抢 `tsnet` 状态目录**），待 Studio 退出释放锁后自动初始化内核接管出借；<br>3. **异常接管提示**：附着模式下若托盘进程意外退出，工作台顶栏给出重连/一键进程内接管选项，不闪退、不丢失聊天与 Diff 视图。 |
| **S-CORE-03** | 不破坏简单模式全局配置且防优先级倒挂 | **P0** | 工作台拉起每个第三方 Agent 子进程时，通过子进程环境变量与高优先级临时覆写参数注入会话专属本地网关路径 `/_s/<sessionID>`，**严禁改写**用户宿主机的 `~/.codex/config.toml`、`~/.claude/settings.json` 或 `~/.gemini/antigravity-cli/settings.json`（及 `~/.gemini/settings.json`）；同时必须确保会话级注入优先级高于用户此前在简单模式写入上述全局配置文件中的 `env` 地址，且不在进程命令行参数中明文暴露网关密钥（崩溃遗留的临时会话设置文件在下次启动时自动清扫）。 |
| **S-CORE-04** | 全局设置与凭证 100% 复用 | **P0** | 工作台复用 `<AppDataDir>/config.json` 与同一套 `tsnet` / `cpa/auths` 状态目录；在工作台设置弹窗中通过完备的本地控制面接口 100% 复用简单模式的组网、本机凭证扫描/导入/OAuth、双代理、主题与搭子配对/屏蔽视图，配置与节点别名双向实时同步。 |

### 4.2 Git Worktree 多线程并发管理（`S-WT-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-WT-01** | 新建项目与按项目划分会话列 | **P0** | 左侧会话列常驻 **`+ 新建项目`** 入口，支持两种建立项目的方式：① 导入本地已有 Git 仓库或普通文件夹；② 新建本地空白项目目录（可选自动执行 `git init` 初始化默认分支；若尚无首个 Commit 则自动将新对话默认工作区模式设为 `直接工作区` 或可选生成初始空提交）。左侧会话列以**项目**为一级分组折叠展示全部会话（新建项目即使尚无会话也立即可见，分组支持快捷 `[+]` 新建该项目对话、展示当前默认分支/未提交变更计数与移除项目）。 |
| **S-WT-02** | 直达式新对话页与顶部项目/基线分支选择 | **P0** | 点击 **`+ 新建对话`** 直接打开一个新对话页面（草稿态，无前置配置弹窗打断），页面上方直接提供 **已建立的项目** 与 **已有基线分支** 下拉选择器，以及两种工作区模式切换（首条消息发送前可自由切换，零空 Worktree 副作用；发出首条消息时按最终选定的项目与基线分支完成物化并归入左侧对应项目分组）：<br>1. **隔离 Worktree（默认推荐）**：基于顶部选定的已有基线分支自动执行 `git -c core.longpaths=true worktree add -b ember/<slug>-<short4>` 创建独立工作树与派生工作分支（顶栏清晰展示 `ember/<slug>-<short4> ← <基线分支>`），默认置于**与原仓库同盘的受管兄弟目录**（自动避开 monorepo 父目录、只读盘符根目录及 OneDrive/iCloud/Dropbox 云同步目录，可自定义全局根目录，避免 Windows 跨盘符 I/O 损耗、C 盘膨胀与 `MAX_PATH` 260 字符限制），支持可选自动拷贝 `.env*` / `.worktreeinclude` 本地未跟踪配置；当仓库尚无首个 Commit 时自动引导回退 `Direct` 模式；<br>2. **直接工作区（Direct）**：直接在原仓库目录的选定已有分支上工作（若目标分支与当前 `HEAD` 不一致且工作区有未提交改动，阻断切换并建议改用隔离 Worktree），适合快速问答或单线程小改动。 |
| **S-WT-03** | 线程生命周期与抗锁死清理 | **P0** | 支持对 Worktree 线程进行重命名、归档、删除；删除 Worktree 线程前自动检测是否存在未提交修改或未合并提交，给出明确的二次确认与选项（仅删除 Worktree / 同时删除本地派生分支 / 保留分支）；若外部 IDE / `gopls` 暂时占用文件句柄导致删除失败，自动记入后台 `pending_cleanup` 队列重试清理，不阻塞界面删除操作。 |
| **S-WT-04** | 一键唤起外部 IDE | **P0** | 线程顶栏与文件右键菜单支持一键在外部编辑器（自动探测本机已安装的 VS Code、Cursor、Windsurf、Zed、Goland/JetBrains 或系统文件管理器）中直接打开当前 Worktree 目录或定位到指定文件行号。 |

### 4.3 第三方 Agent Harness 原生接入（`S-AGT-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-AGT-01** | 自动环境探测与就绪检查 | **P0** | 自动扫描 `PATH` 及常见用户目录中的 `claude`、`codex`、`agy`（Google Antigravity CLI）及用户配置的自定义 ACP 可执行文件，展示版本号、可用状态与缺失时的安装指引命令。 |
| **S-AGT-02** | 三大主流编程 Agent 原生驱动与窄栏分区 | **P0** | 最左侧 Agent 窄栏按已接入 Agent 分区展示，新建线程自动原生绑定当前激活的 Agent（不做会话中途切换 Agent），零魔改驱动原版子进程并完整保留其原生工具链、Skills、Hooks、MCP 与提示词行为：<br>1. **Claude Code**：通过双向 NDJSON 流协议（`--output-format stream-json --input-format stream-json --permission-prompt-tool stdio`）实时渲染思考块、文本流、工具调用卡片与工具结果；<br>2. **Codex**：通过官方 `codex app-server`（JSON-RPC 2.0 over `stdio`）驱动持久化 Thread/Turn/Item，禁用 WS 走 EmberMesh HTTP SSE 网关；<br>3. **Antigravity**：通过官方 Antigravity CLI 原生 ACP 服务 `agy --gemini-dir <isolated-dir> acp --process-per-session`（ACP v1 JSON-RPC 2.0 over `stdio`，通过独立会话目录零污染注入 `modelProvider: "gemini"` + `customModelsConfig` 及 `GOOGLE_GEMINI_BASE_URL` / `GEMINI_API_KEY`）驱动。 |
| **S-AGT-03** | 通用 ACP 插件协议扩展 | **P1** | 内置标准 **Agent Client Protocol (ACP)** 通用适配器，用户可在设置中添加任意支持 ACP 的第三方 CLI Agent（指定启动命令、参数、适用协议族与环境变量模板），添加后自动作为独立图标出现在最左侧 Agent 窄栏（如 OpenCode、Goose、Gemini CLI `gemini --acp` 等）。 |
| **S-AGT-04** | 工具执行权限审批卡片 | **P0** | 当第三方 Agent 请求执行高风险 Shell 命令、写入工作区外文件或进行需审批的工具调用时，在对话流内渲染结构化审批卡片（显示精确命令/路径差异），提供 **`仅本次允许`** / **`本线程自动允许编辑`** / **`拒绝`**，并支持线程级权限模式选择（`逐次询问` / `自动允许文件编辑` / `全自动执行`；Studio 不提供 OS 级沙箱，Codex 与 `agy acp` 可叠加各自原生 sandbox 策略）。 |
| **S-AGT-05** | 会话中断与原生恢复 | **P1** | 1. 支持推理中途点击 `停止` 立即中止当前 Turn；<br>2. 重启 Studio 后按各自 Agent 的原生会话标识（`claude --resume` / `codex thread/resume` / `agy acp` `session/resume`）无损恢复历史对话记录并续聊；同一仓库如需使用不同 Agent，直接切换左侧 Agent 窄栏新建或打开对应 Agent 线程即可，无需做有损的跨 Agent Session 转换。 |

### 4.4 EmberMesh 会话级算力池与主权集成（`S-QUOTA-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-QUOTA-01** | 会话级统一选机选模、节点别名 & 零重启热切 | **P0** | 每个线程独立维护自己的 `SessionRoutePolicy`（`inherit` / `manual` / `failover` / `smart_burn`）与目标模型：点选具体机器模型时按该线程 `自动转移` 开关映射为 `failover`（默认）或严格锁定的 `manual`（目标离线时返回 `503` 而绝不静默回退偷烧本机额度）；点选 `临期优先` 映射为 `smart_burn`（自带跨机自动转移）。切节点 **0 次 Agent 子进程重启**，下一次推理立即生效；支持自定义节点别名（如 `本机`、`em-home`、`em-alex`），通过快照实时同步至工作台与托盘。 |
| **S-QUOTA-02** | 按机器分组的可用模型与实时 5h/分池额度展示 | **P0** | 输入框统一胶囊及展开浮层实时展示网格内每台机器针对当前 Agent 渠道（Claude / Codex / Gemini / Antigravity 分池）通过内存模型注册表采集的可用模型清单、订阅档位（如 `Max` / `Pro` / `Plus` / `Ultra`）、5h/周余量进度条、分池余量、重置倒计时与 P2P/DERP 延迟；推理中在侧栏与左侧 Agent 窄栏展示微弱呼吸状态。 |
| **S-QUOTA-03** | 全路由模式外部/搭子节点强制合规确认 | **P0** | 延续主线安全红线：无论在 `manual`、`failover`、`smart_burn` 还是 `/_node/*`、`model@*` 模式下，**凡未列入 `approved_external_node_ids` 的外部/搭子节点一律不得静默命中**（自动候选池默认剔除未授权外部节点；用户在 UI 首次点选外部节点时弹出保密合规确认弹窗，确认落盘后方可参与路由；屏蔽节点灰显且禁止选择）。**存量用户升级**：旧版仅在手动指定远端节点时触发确认，`smart_burn` / `failover` 用户的确认名单通常为空；升级后首次启动若检测到此情况，弹出一次性批量合规确认，确认前相关远端节点标注“待确认”且不参与自动候选，避免升级后远端节点静默消失。 |
| **S-QUOTA-04** | 每轮回复零污染回合聚合归属脚标与故障转移提示 | **P0** | 针对单 Turn 内 Agent 多步工具循环发起的 `1..N` 次 LLM 请求进行回合级聚合，在每条助手回复底部渲染主干模型、请求次数、累计推理耗时、命中节点（或跨节点切换轨迹）与最新剩余百分比（自动过滤辅助标题生成等微请求干扰）；发生跨机故障转移时在对话时间线内插入轻量事件横幅，全程严禁篡改模型对话历史。 |
| **S-QUOTA-05** | 顶栏本机出借主权快捷控制 | **P0** | 顶栏提供本机出借策略（`锁定` / `常规留底` / `仅借临期`）、留底阈值微调、实时借出并发状态与 **`一键断开外部借用`** 按钮，与托盘小进程完全同步。 |
| **S-QUOTA-06** | 外部客户端通用虚拟模型路由（`model@node`） | **P1** | 同步在网关层开放虚拟模型后缀解析（兼容 JSON Body 顶层 `"model"` 与 Gemini 协议 URL 路径 `/v1beta/models/<model>@<node>:...`，大小写与连字符/下划线自动兼容，如 `claude-sonnet-4-6@home-pc`、`gpt-5.3-codex@smart-burn`、`gemini-4-neon-high@em-home`），让未迁移至 Studio 的外部客户端（Cursor / OpenCode / Zed / Cherry Studio 等）也能通过原生模型选择框按请求选节点。 |

### 4.5 右侧工作区检查器（Diff 审查、文件浏览/轻编辑与全局搜索，`S-DIFF-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-DIFF-01** | 四视角实时变更文件树与单文件暂存/撤销 | **P0** | 自动监听当前线程 Worktree 文件变更（`fsnotify` + 防抖刷新），列出已修改、新增、删除、未跟踪文件及 `+added / -removed` 行数统计；支持四种 Diff 视角切换（`未提交` / `已暂存` / `最近一轮` / `相对基线`）、单文件 `暂存` / `取消暂存` / `撤销`（内联二次确认）及一键跳转文件面板打开完整文件。 |
| **S-DIFF-02** | Unified / Split 代码 Diff 视图、Hunk 导航与行级批注 | **P0** | 支持语法高亮的 Unified（行内）与 Split（双栏）差异视图，内置 Hunk 导航条（`第 1/N 处`、上/下一处跳转）；支持在 Hunk 导航条或点击 Diff 行号栏发起内联代码评审 **`批注`**（支持 `回填输入框` 或 `直接发送`，会话推理中自动安全回落填入输入框不打断推理）。 |
| **S-DIFF-03** | 文件/代码块回滚、提交历史浏览与快捷 Git 操作 | **P1** | 支持按单文件（内联确认）或单 Hunk（`未提交` / `最近一轮` 模式）一键撤销回滚；提供极简 Git 工具条（单文件暂存/取消暂存、填写 Commit Message 暂存并提交或在 `已暂存` 模式仅 **`提交已暂存`**、一键合并回基线分支）；支持在 `变更` 顶栏一键切换只读 **提交历史浏览器**（懒加载分页、Merge 提交 `--first-parent` 差异、复制完整 Commit SHA、Unified/Split 只读 `DiffView`、Hunk 导航与一键跳转文件面板）。 |
| **S-DIFF-04** | 三标签工作区检查器（变更 / 文件 / 搜索）与对话联动 | **P0** | 右侧面板提供 **`变更` / `文件` / `搜索`** 顶栏三标签切换（持久化至 `prefs.json`，草稿态选中项目即可直接浏览与搜索）：<br>1. **文件树、快筛与内联 CRUD**：按需懒加载工作区目录树（过滤 `.git`/`node_modules` 等噪音目录，叠加 Git 状态着色与文件名快筛），支持工具栏与行菜单 **`新建文件` / `新建文件夹` / `重命名` / 内联确认 `删除`**（新建文件自动以编辑模式打开，重命名与删除实时联动已打开标签页与 Diff 状态，`Escape` 收起内联条），并支持引用为对话附件、插入 `@path`、复制相对路径、外部编辑器打开与文件管理器定位；<br>2. **多标签阅读、轻编辑、代码大纲与行级批注**：支持源码（默认只读零 IME 抢占，可切编辑模式轻改并 `Ctrl+S` 保留原始 LF/CRLF 原子保存、含 `Ctrl+F` 页内查找、脏标签关闭确认与外部修改/删除冲突提示）、内联 **`代码大纲`** 抽屉（支持 Go 标准库 AST、Markdown 标题及 TS/JS/Python/Rust/TOML/YAML/JSON，基于 FNV-1a 哈希缓存并支持符号筛选与点击直跳定位）、按当前选区或光标行发起内联 **`批注`**（回填/直发对话）、Markdown 渲染预览/源码切换、PNG/JPEG/GIF 图片与缩放灯箱预览；<br>3. **工作区全文搜索**：支持 `Ctrl+Shift+F` / `Cmd+Shift+F` 一键呼出并聚焦搜索框，支持区分大小写（`Aa`）、正则表达式（`.*`）与路径 glob / `!排除` 过滤，结果按文件折叠分组展示、点击行即跳至 `文件` 面板对应行号；<br>4. **对话全链路文件点击跳转**：自动识别并缓存当前工作区内的文件路径与行号引用（索引后台异步加载、热帧零磁盘扫描），覆盖 5 类交互入口——助手回复 Markdown（支持 `file://`、相对/绝对路径、行内代码与裸路径，跳过围栏代码块与外链）、工具调用卡片文件名胶囊（支持压缩路径索引补全与 Codex `changes`，点击直接定位不误展开抽屉）、消息附件与待发送附件预览芯片及用户消息 `@path:L#` 引用芯片、权限审批卡片「查看文件」快捷入口、以及右侧 Markdown 预览相对链接；点击任一入口均自动展开右侧面板并定位至对应文件或行号，`最近一轮` 模式同步追踪当前线程最近一轮助手修改的文件集合。 |

### 4.6 内置跨平台终端（`S-TERM-*`）

| 需求编号 | 模块名称 | 优先级 | 详细规格说明 |
| :--- | :--- | :---: | :--- |
| **S-TERM-01** | Worktree 绑定多标签终端 | **P0** | 底部可折叠终端抽屉（快捷键 ``Ctrl+` `` 呼出/收起），每个线程默认打开工作目录位于该线程 Worktree 的原生 Shell（Windows: PowerShell/pwsh，macOS/Linux: `$SHELL`），支持单线程开多个终端标签页。 |
| **S-TERM-02** | 纯 Go 免 CGO PTY 与原生 GPU 终端渲染 | **P0** | 后端基于纯 Go PTY（Windows ConPTY + Unix PTY，全程保持 `CGO_ENABLED=0` 构建）与纯 Go VT100/ANSI 终端状态机，前端直接基于 Viva 原生 `gfx.RoleTerminal` 焦点路由与 GPU 字符网格绘制，原生支持 256 色/真彩色、原始控制键（`Ctrl+C` / `Alt` / 方向键）、光标处 CJK 中文 IME 输入法、文本选区复制粘贴与自适应 Resize。 |
| **S-TERM-03** | 一键注入线程算力环境（归属隔离） | **P1** | 终端标签栏提供开关/按钮 `⚡ 注入当前线程算力路由`，开启后自动在该终端注入指向派生子路由 `/_s/<sessionID>~term` 的 `ANTHROPIC_BASE_URL`、`OPENAI_BASE_URL`、`GOOGLE_GEMINI_BASE_URL`：既完全继承该线程选定的远端电脑额度策略，又与对话流气泡的 Turn 归属统计清晰隔离、互不串扰。 |

### 4.7 安全、隐私与零云端承诺（`S-SEC-*`）

1. **物理网卡零暴露与跨平台真实文件 ACL**：本地网关与新增控制面接口严格绑定 `127.0.0.1` 并统一执行回环 `Host` 白名单校验（含 `/_embermesh/status`）；`runtime.json` 控制令牌在 macOS/Linux 强制 `0600` 权限，在 **Windows 强制写入仅当前登录用户 SID（`TOKEN_USER`）可访问的 NTFS Protected DACL**；对 `/_embermesh/control/*`、`/_s/*` 与 `/_embermesh/status` 严格拦截一切非空 `Origin` Header，对兼容第三方桌面客户端的通用 `/v1/*`、`/v1beta/*`、`/_node/*` 精准拦截 `http://` / `https://` 网页 `Origin`（兼容 Electron/Tauri 桌面端的 `file://` / `app://` 等非网页协议）；Studio 会话 `/_s/<sid>` 独立采用 32 字节随机会话令牌前置鉴权（不受全局 `LocalGatewayAPIKey` 为空或非空影响），杜绝本地网页 CSRF 盗刷额度与 DNS Rebinding 探测。
2. **网关零正文日志（Zero-Payload Logging）**：`internal/gateway`、`internal/mesh` 与 `embermesh-node` 严禁记录任何 Prompt、代码、Diff 或模型回复正文；跨机 `tsnet` 隧道中仅透传无状态推理请求。
3. **工作台会话纯本地紧凑存储**：Studio 的线程历史、工作区索引与本地偏好仅以块级合并后的紧凑 JSONL 存于本机 `<AppDataDir>/studio/` 目录，**绝不上传任何云端服务器，也绝不跨机同步给搭子或远端出借机**。
4. **子进程生命周期洁癖**：关闭线程或退出 Studio 时，强制回收该线程拉起的 Agent 子进程树（Windows Job Object / Unix 进程组）与 PTY 终端进程树，杜绝后台孤儿进程残留与 Worktree 目录锁死。

---

## 5. 非功能性指标与验收基线（SLOs）

| 指标类别 | 验收目标 |
| :--- | :--- |
| **进程架构与构建依赖** | **严格原生单进程渲染**（0 个 `msedgewebview2.exe` / Electron 进程）；日常构建仅需 `go build`（Windows/Linux `CGO_ENABLED=0`，无 Node.js / WebKitGTK 依赖） |
| **简单模式（`embermesh-node`）内存** | Viva 托盘或无头模式下 **≤ 145 MB**（以 Windows Private Working Set 为准，空闲态 0% CPU · 0 GPU 帧提交），关闭 Studio 后不受任何影响 |
| **工作台模式（`embermesh-studio`）内存** | 打开完整三栏工作台 + Diff + 终端时：**Attach 附着模式 Studio 单进程 ≤ 140 MB**（与后台 `embermesh-node` 双进程合计 ≤ 285 MB，换取关窗不断流独立生命周期）；**Embed 单体内嵌模式（单进程含 `tsnet` + `CPA`）≤ 240 MB**（均不含外部第三方 Agent CLI 子进程） |
| **工作台模式冷启动** | 附着已有托盘时 **≤ 200 ms** 首帧上屏进入可输入状态（含 `runtime.json` 探活与本地索引加载，不含外部 Agent CLI 首次子进程拉起）；无托盘自启动内核时 ≤ 1.5 s |
| **会话级切换节点生效延迟** | 界面点击切换至内存路由表生效 ≤ 10 ms，**0 次 Agent 子进程重启** |
| **终端与 Diff 渲染响应** | 本地 PTY 敲键回显与 Diff 滚动 ≤ 16 ms（60 FPS+ 原生 GPU 渲染）；Agent 编辑文件后 ≤ 300 ms 自动刷新 Diff |
| **跨平台兼容** | Windows 10 1809+ / Windows 11（`CGO_ENABLED=0`，零 WebView2 Runtime 依赖）、macOS 13+（Metal）、Linux（Vulkan / CPU 回退） |

---

## 6. 分阶段交付里程碑（Roadmap，与 Tech Spec 5 阶段严格对齐）

> **前置收口状态**：[PLAN_VIVA_MIGRATION.md](./PLAN_VIVA_MIGRATION.md) Step 5 已完成（简单模式托盘已切至 Viva，仓库已移除 Wails v3 与 `frontend/`），直接在 100% 纯 Go 干净主干上切出 `feat/workbench` 推进以下 5 个里程碑：

| 阶段 | 目标名称 | 核心交付物 | 验收标准 |
| :--- | :--- | :--- | :--- |
| **M0 (Phase 0)** | **同仓双入口 + 网关会话路由与完备控制面底座** | `cmd/embermesh-node`（保留 `io.embermesh.app` 单实例锁）与 `cmd/embermesh-studio` 拆分及内嵌图标资源包化；`kernel.lock` + Windows DACL `runtime.json`；`gateway` 支持 `/_s/<sid>` 前置会话令牌鉴权、`/_node/<sel>`、Gemini 路径模型提取、严格 `manual` 防静默回落本机、全模式外部合规过滤与完备本地控制面 REST/SSE API | 两套入口共享 `internal/` 单测全绿；并发会话请求精准分流且未授权外部节点零静默泄露；网页 `Origin` 访问控制面及推理端点均返回 `403`；`MeshSnapshot` 完整携带节点别名与审批状态；存量 `smart_burn` 配置升级触发批量合规确认 |
| **M1 (Phase 1)** | **Attach-or-Embed 桥接 + Viva Agent 窄栏与项目分组骨架** | `workbench/bridge` 协同状态机；`internal/ui` `MeshController` 接口化解耦与完备控制面对接；Studio 标准桌面窗口（`WindowCustomTitlebar` + `TitlebarInsets` 安全边距 + macOS 独立 `Info-studio.plist`）、最左侧 52px Agent 窄栏、按项目划分会话列、直达式新对话页顶部项目/基线分支选择器、顶栏主权抽屉与输入框底部统一「节点×模型×额度」选择器 | 附着已有托盘单进程 ≤ 140 MB，顶栏按钮在三端零遮挡并正常显示在任务栏/Dock；点击 `+ 新建对话` 直达新对话页并可切换项目与基线分支；切换 Agent 窄栏联动切换会话列表与按机器分组的可用模型/分池余量；重命名节点别名与设置项双端实时同步；先开 Studio 后开托盘零锁冲突 |
| **M2 (Phase 2)** | **Claude Code & Codex 适配器 + 流式对话与聚合归属** | `procutil` 进程树回收、`store` 块级紧凑 JSONL、`claude` & `codex` 适配器（防 `settings.json` 倒挂、启动清扫残留令牌文件与环境变量传密）、`MessageScroller` + `Markdown` + 审批卡片 + 带在途屏障对齐的 Turn 聚合归属脚标 | 对话中途热切本机/远端节点 0 子进程重启生效；多步工具调用（含并发子调用）回合底部零漏单准确聚合展示模型、请求次数、耗时与最新 5h 余量 |
| **M3 (Phase 3)** | **新建项目/分支枚举 + 同盘 Git Worktree 多线程 + 只读整文件 Diff + GPU 终端** | 新建/导入项目（空仓库默认 `Direct`）、`ListBranches` 基线分支枚举与首条消息延迟物化同盘受管 Worktree（避开云同步目录、含 `longpaths`、`.env*` 拷贝、Direct 脏区保护与 `pending_cleanup` 延迟回收）+ `fsnotify` 子树监听 + 右侧只读 `codeeditor.DiffView` + 底部 `go-pty` + `charm.land/cvt`（含响应管道回写）+ `gfx.RoleTerminal` 终端（含 `~term` 路由注入）+ 外部 IDE 唤起 | 新建对话页顶部选定项目与基线分支后，双 Worktree 线程并发改代码互不污染，右侧 Diff ≤ 300 ms 刷新，底部原生 GPU 终端中文 IME、PowerShell 光标查询与 `go test -v` 流畅零死锁，删线程抗句柄锁死 |
| **M4 (Phase 4)** | **Antigravity CLI / 通用 ACP + Hunk 回滚/快捷提交 + `model@node`** | `agy acp`（Antigravity CLI）与通用 ACP 沙箱适配器（接入左侧 Agent 窄栏）+ 单 Hunk 精准回滚/快捷提交 + 网关 `model@node`（同时覆盖 JSON 顶层 `"model"` 与 `/v1beta/models/<model>@<node>:...`）+ `viva/headless` 全链路回归单测 | 左侧 Agent 窄栏支持 Claude Code / Codex / Antigravity 及自定义 ACP 并行独立工作并原生恢复会话（Antigravity 准确展示 `gemini-4-neon` 等模型归属）；工作区单 Hunk 回滚与快捷提交正常；外部客户端传 `model@smart-burn` 零正文误伤、零 `Content-Length` 挂起；三态主题无头 CI 全绿 |
