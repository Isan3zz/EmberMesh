# 产品需求文档（PRD）：跨设备 AI 订阅算力 P2P 协同借用客户端（代号：EmberMesh）

> **文档版本**：v1.2（全栈选型锁定定稿版）  
> **更新日期**：2026-12-24  
> **产品定位**：零公网服务器 · 免管理员权限 · 凭证不出本机 · 原生住宅 IP 防封号的跨设备 / 熟人搭子 AI 额度借用网格  
> **产品形态**：跨平台单二进制原生系统托盘客户端（`Wails` + `React` + `Go` 用户态 P2P 组网与多协议内核，支持 macOS / Windows / Linux）  
> **支持生态**：下游全兼容 Codex CLI、Claude Code、Gemini CLI、Cursor、Cline、OpenCode、Cherry Studio 等主流编程 Agent  

---

## 1. 产品背景、核心痛点与差异化护城河

### 1.1 为什么“单机多号代理”与“公网中转号池”解决不了我们的真实痛点？
市面上已有成熟的本地多账号协议转换工具（如 `CLIProxyAPI` 及其桌面托盘壳 `Quotio`、`霖君` 等），但它们均建立在**“将所有账号凭证集中拷贝到同一台能自由出公网的机器上无差别轮询”**的前提之上。在以下三大高频真实场景中，传统单机代理或公网服务器方案完全失效：

1. **受限办公网“出不去”且“不敢存”（企业内网与终端合规隔离）**：
   - 开发者在公司办公电脑上往往**没有系统管理员（Admin / Root）权限**，无法安装虚拟网卡（TUN）全局代理，且企业防火墙常阻断海外 AI 域名；
   - 同时，办公电脑普遍装有企业终端安全审计（EDR / MDM），若将个人主账号（绑定私人对话历史与支付信息）的 OAuth `refresh_token` 落盘保存在公司电脑硬盘上，存在严重的个人隐私与账号凭据暴露风险。
2. **高价订阅异地 / 机房 IP 跳变封号风险（\$200 Pro / Claude Max 防风控刚需）**：
   - OpenAI 与 Anthropic 对高阶订阅的共享风控极严。若将同一账号凭证同时部署在“家里电脑（住宅宽带 IP）”与“公司电脑（万人共用的机场代理 IP / 企业出口 IP）”交替刷新请求，或架设在公网云服务器（IDC 机房 IP）上中转，极易触发异常 ASN 跳变与机房号池风控，导致高价订阅直接封号。
3. **跨设备及熟人开发搭子间的“有主权底线互借”（Zero-Trust Peer Lending）**：
   - 个人多设备（工作机 + 家里主力机）或 **2~3 名熟人开发搭子**之间，常出现“一方休假额度 100% 闲置即将重置过期，另一方赶项目触发 5h 限流”的错配；
   - 朋友之间**绝不可能直接交出自己的账号密码或 OAuth Token 文件**，也不愿专门购买维护公网服务器；同时号主需要绝对的控制权——**“给我自己保留 20% 额度底线”、“仅开放距重置不足 60 分钟的临期废料额度”、“我坐回电脑前随时一键锁死”**。

### 1.2 EmberMesh 的核心解决思路与定位边界
EmberMesh **不重复造单机协议转换的轮子**，而是将成熟的协议引擎装进免权限的去中心化 P2P 网络中，确立 **“本地上下文与工具执行留存 + 远端原生住宅出口无状态推理借用”** 架构：

| 对比维度 | 传统单机多号壳 / 公网 CPA 号池 | EmberMesh（跨设备 P2P 算力借用网格） |
| :--- | :--- | :--- |
| **凭证物理位置** | 必须把所有 Token 拷贝汇集到同一台电脑或公网服务器 | **凭证绝对不出本机（Zero Token Sync）**，公司电脑或借用方零凭证落盘 |
| **出站网络指纹** | 多设备各自挂不同机场节点或走 VPS 机房 IP，极易风控封号 | **100% 原生住宅出口**，请求永远从号主家里的日常固定宽带发出 |
| **组网与权限门槛** | 跨网需自购公网 VPS + 域名 TLS + Redis，或需管理员装 VPN | 内嵌用户态 **`tsnet`**，**零公网服务器、免管理员权限、零物理端口暴露** |
| **使用权与调度哲学** | 号池无差别榨干，无“号主自用保护”概念 | **主权借用守卫**：保留底线（如 15%）、仅出借临期额度、并发限制、一键锁死 |

---

## 2. 系统架构与核心数据流

### 2.1 “EmberMesh 网格层 + CLIProxyAPI SDK 引擎层”双层融合架构

为原生支持当下与未来的各类编程 Agent（Codex CLI、Claude Code、Gemini CLI 等）并免除跟进各家上游 TLS/Header 反风控指纹的维护泥潭，Go 守护进程采用**同进程免 Fork 内嵌 `CLIProxyAPI/v8` 官方 Go SDK** 的分层设计：

```mermaid
flowchart TB
    subgraph Work["借用端：办公电脑 / 搭子电脑 (单二进制运行 · 无个人凭证 · 无管理员权限)"]
        AGENTS["全生态编程 Agent (Codex CLI / Claude Code / Gemini CLI / Cursor / OpenCode)"]
        subgraph QM_W["EmberMesh 单进程客户端 (Wails + Go 内核)"]
            UI_W["Wails 原生托盘悬浮面板 (React + Tailwind 内嵌资源)"]
            GW_W["EmberMesh 全协议透明流式网关 (127.0.0.1:17890)"]
            ROUTER["Provider 感知智能路由器 & 有界重试缓冲 (≤32MB)"]
            CPA_W["内嵌 CLIProxyAPI/v8 SDK (127.0.0.1:17892 · 处理本机自有账号)"]
            TS_W["Embedded tsnet (用户态 WireGuard 虚拟网卡)"]
        end
        AGENTS -->|"OpenAI / Responses / Anthropic / Gemini 协议"| GW_W
        GW_W --> ROUTER
        UI_W <-->|"Go 进程内内存直调 & 事件推送 (零控制端口)"| ROUTER
        ROUTER -->|"路由至本机账号"| CPA_W
        ROUTER -->|"借用远端节点"| TS_W
    end

    subgraph Mesh["跨网段端到端加密隧道 (免公网服务器)"]
        WG["Tailscale WireGuard E2EE (国内同城 UDP P2P 直连 / HTTPS DERP 穿透企业防火墙)"]
    end

    subgraph Home["出借端：家里主力电脑 (持有高价订阅 · 家庭住宅宽带)"]
        subgraph QM_H["EmberMesh Go 守护进程"]
            TS_H["tsnet Internal Listener (仅虚拟网内存态可达)"]
            GUARD["主权借用守卫 (WhoIs/搭子白名单 + 15% 保留底线 + 仅临期可借策略)"]
            NORM_Q["多渠道额度归一化器 (内存直读 coreauth.Manager 实时信号)"]
            CPA_H["内嵌 CLIProxyAPI/v8 SDK (127.0.0.1:17892 · OAuth 刷新 + uTLS 反风控 + 协议互转)"]
        end
        TS_H --> GUARD --> CPA_H
        CPA_H -.->|"毫秒级响应头被动信号"| NORM_Q
    end

    UPSTREAM["OpenAI Codex / Anthropic Claude / Google Gemini 官方接口"]

    TS_W <==>|"零物理网卡监听"| WG <==>|"低延迟流式透传"| TS_H
    CPA_H -->|"家庭宽带原生 IP (可选经本地 SOCKS5/HTTP 出海代理)"| UPSTREAM
```

> [!IMPORTANT]
> **双通道代理分流（Split-Proxy）与免 Fork 内嵌优势**：
> 1. **国内直连不绕路**：出借端（Home-PC）仅在 `CLIProxyAPI` SDK 层配置 `requests.proxy-url`（如 `socks5://127.0.0.1:7890`）用于最后一跳访问海外 AI 接口，无需开启全局 TUN 接管系统路由；办公电脑与家里电脑之间的 `tsnet` 流量始终走国内宽带毫秒级 P2P 直连。
> 2. **零侵入持续升级**：`cliproxy.Service` 在进程内静默绑定 `127.0.0.1:17892`，并通过 `WithCoreAuthManager(coreMgr)` 与 EmberMesh 共享内存态凭证与实时额度信号（`Auth.Quota.Signals`）。每当上游厂商更新 CLI 反风控指纹或发布新模型，仅需 `go get -u` 更新 SDK 依赖即可零成本同步社区最新适配。

### 2.2 技术栈选型（纯 Go + Wails 单进程单二进制架构）
- **应用容器与桌面系统托盘 UI 层**：`Wails` + `React` + `TypeScript` + `Tailwind CSS`
  - 前端静态资源通过 Go `embed` 编译封入**唯一单可执行文件**（Windows 单 `.exe` 拷入办公电脑免安装即用，macOS 标准 `.app/.dmg`），调用操作系统原生 `WebView2` / `WKWebKit` 渲染 `370×560` 无边框圆角托盘悬浮窗（Popover），无需开启任何浏览器，闲置关闭弹窗时内存开销极低。
  - 前后端交互直接走 **Wails Go 进程内函数绑定与事件总线**，彻底消除 Sidecar 双进程守护、僵尸孤儿进程、端口冲突与本地浏览器 CSRF 攻击面。
- **核心网格与多协议内核层**：`Go 1.26+`
  - **免权限 P2P 组网**：`tailscale.com/tsnet`（进程内用户态网络栈，物理网卡零开放端口）。
  - **多协议与反风控引擎**：同进程免 Fork 内嵌 `github.com/router-for-me/CLIProxyAPI/v8`（`sdk/cliproxy`、`sdk/cliproxy/auth`、`sdk/auth`、`sdk/config`，MIT 协议），关闭其内置的 `home`、`discovery`、`plugins` 与远程管理端口，保持极简纯净运行。

### 2.3 多 Agent 全协议透传与 Tool Calling 本地执行边界

```mermaid
sequenceDiagram
    autonumber
    participant A as "本地编程 Agent (Codex CLI / Claude Code)"
    participant GW as "借用端 EmberMesh (:17890)"
    participant HG as "出借端主权守卫 (tsnet)"
    participant CPA as "出借端内嵌 CPA SDK (:17892)"
    participant UP as "官方上游 (OpenAI / Anthropic)"

    A->>GW: "POST /v1/responses 或 /v1/messages (携带本地代码上下文与 tools)"
    Note over GW: "识别请求协议与模型族，按路由策略选定 Home-PC，写入 ≤32MB 有界重试缓冲"
    GW->>HG: "经 tsnet 加密隧道全路径透明转发 (保留 Anthropic-Beta / User-Agent 等特征头)"
    Note over HG: "校验节点身份、出借开关、保留额度底线 (≥15%)、并发上限 (≤2)"
    HG->>CPA: "转发至本机回环 127.0.0.1:17892"
    Note over CPA: "无状态清洗 / 跨协议翻译 + 注入本机 OAuth Token + Chrome/Claude uTLS 指纹握手"
    CPA->>UP: "经家庭宽带出口 / 本地 SOCKS5 代理发起上游请求"
    UP-->>CPA: "200 OK + 实时限额响应头 (x-codex-* / anthropic-ratelimit-*) + SSE 流"
    Note over CPA,HG: "coreauth.Manager 自动更新内存额度快照，守卫在内部响应头捎带最新余量"
    CPA-->>GW: "FlushInterval=-1 零缓冲流式回传 SSE (含 tool_calls)"
    GW-->>A: "实时输出模型推理与工具调用指令"
    Note over A: "在办公电脑本地执行文件读写、编译与单测 (出借端全程不接触办公机文件系统)"
```

---

## 3. 功能需求明细（Functional Requirements）

优先级定义：**P0**（MVP 最小闭环必做）、**P1**（核心体验与主权风控增强）、**P2**（进阶生态扩展）。

### 3.1 免权限组网、熟人配对与双代理分流（Mesh & Split-Proxy）

| 需求编号 | 功能名称 | 优先级 | 需求详细描述 |
| :--- | :--- | :---: | :--- |
| **N-01** | 用户态免提权组网 | P0 | 支持跳转浏览器完成 Tailscale 登录或填入 `AuthKey`，进程内启动 `tsnet` 节点（默认名 `em-<hostname>`），无需安装虚拟网卡驱动或系统管理员权限。 |
| **N-02** | 节点自动发现与链路遥测 | P0 | 自动扫描可达的 `em-*` 节点，实时展示在线状态、连接模式（`P2P 直连` / `DERP 中继`）、Ping 延迟及远端支持的 AI 渠道列表（如 `Codex Pro`、`Claude Max`）。 |
| **N-03** | 个人免密 + 熟人搭子配对鉴权 | P0 | **个人多机模式**：`tsnet.WhoIs` 校验归属同一 Tailnet 个人账号时自动互信；<br>**搭子互借模式（兼容 Tailscale Node Share 与 Tagged Key）**：支持生成一次性或固定 **“借用配对密钥（Cluster / Pairing Secret）”** 进行 HMAC 签名校验，并在出借端显示借用方设备名，支持单独拉黑或撤权。 |
| **N-04** | 双通道代理独立分流 | P0 | 独立配置 **“AI 上游出站代理”**（`socks5://` / `http://`，透传给内嵌 CPA SDK 访问海外 AI 接口，不干扰国内 `tsnet` P2P 直连）与可选 **“企业内网组网代理”**（供受限办公网连接 Tailscale 控制面与 DERP）。 |
| **N-05** | 私有 Headscale / 国内 DERP | P2 | 支持自定义 Control URL（接入自建 Headscale）与自定义私有 DERP 节点，进一步压低极端企业防火墙阻断 UDP 时的跨网延迟。 |

### 3.2 多渠道凭证隔离与动态额度遥测（Multi-Auth & Quota Normalization）

| 需求编号 | 功能名称 | 优先级 | 需求详细描述 |
| :--- | :--- | :---: | :--- |
| **Q-01** | 隔离式多订阅 OAuth 登录 | P0 | 复用内嵌 CPA SDK 的 `Authenticator` 能力，在独立加密目录托管 Codex（P0 首发）、Claude Code / Gemini CLI / Copilot（P1 开放 UI 入口）OAuth 登录、文件锁保护与休眠唤醒安全刷新；支持可选安全导入本机已有 `~/.codex/auth.json`。 |
| **Q-02** | 混合双轨额度采集与归一化 | P0 | **实时被动嗅探**：同进程直接读取 `coreauth.Manager` 从每次推理响应头提取的 `QuotaState.Signals`（零开销毫秒级感知 Codex `x-codex-*` 与 Claude `anthropic-ratelimit-unified-*`）；<br>**闲置低频巡检**：无请求期间每 10~15 分钟（带随机 Jitter）通过轻量用量接口刷新快照；<br>**统一归一化（`QuotaNormalizer`）**：将不同渠道的限额统一转换为标准动态窗口数组 `QuotaWindow[]`。 |
| **Q-03** | 跨机零延迟捎带同步 | P0 | 除定时与面板打开时拉取 `/internal/v1/status` 外，出借端在每次代理响应头中直接捎带（Piggyback）当前渠道的最新剩余百分比，高频编码时调用端无需轮询即可实时更新托盘进度条。 |
| **Q-04** | 主权出借开关与“仅借临期”模式 | P0 / P1 | 出借端提供三档主权模式：<br>1. **锁定自用（Locked）**（P0）：拒绝一切外部借用；<br>2. **常规共享（Shared with Reserve）**（P0）：高于保留底线时允许借用；<br>3. **仅出借临期余量（Expiring-Only）**（P1）：平时锁死自用，仅当某已激活窗口距重置不足 `N` 分钟（如 60 分钟）时自动开门放行，完美契合熟人搭子间“白送快过期废料额度”场景。 |
| **Q-05** | 额度保留底线守卫（Reserve Guard） | P1 | 出借端支持按渠道设置保留底线（默认主窗口保留 `15%`，长周期周窗口保留 `10%`）；依托毫秒级被动嗅探，一旦触及底线立即拦截新外部请求并返回 `reserve_threshold_reached` 信号。 |

### 3.3 全协议透明网关与智能路由（Universal Gateway & Smart Routing）

| 需求编号 | 功能名称 | 优先级 | 需求详细描述 |
| :--- | :--- | :---: | :--- |
| **R-01** | 全协议多 Agent 本地网关 | P0 | 默认监听 `127.0.0.1:17890`（支持可选本地校验 Key），全路径透明支持 OpenAI Responses（`/v1/responses`）、Anthropic Messages（`/v1/messages`）、Chat Completions（`/v1/chat/completions`）、Gemini（`/v1beta/*`）及 `/v1/models` 聚合列表；完整保留 SSE 零缓冲流与 Tool Calling。 |
| **R-02** | Provider 感知路由与分渠道热切 | P0 | 自动根据下游请求路径/模型名匹配拥有对应可用渠道（如 Codex、Claude 或 Antigravity/Gemini）的在线节点；支持全局统一路由与**按渠道独立选节点/选策略**（例如 Antigravity 走本机、Codex 走 B 机、Claude Code 走 C 机），在托盘点击即可原子热切换，本地正在运行的 CLI 会话无需重启。 |
| **R-03** | 有界缓冲自动故障转移（Failover） | P1 | 网关提供上限 `32MB` 的请求体重试缓冲（超限大包自动降级直通）；当目标节点连接超时（`>5s`）、触发出借底线拒绝或返回上游限流时，在**首字节吐出前**自动切至下一顺位有余量的同渠道节点无感重试；支持可选高级开关“同渠道全空时允许跨协议模型映射兜底”。 |
| **R-04** | 临期额度优先（Smart Burn） | P1 | 严格区分 **“已激活倒计时窗口（`state = active`）”** 与 **“满额未激活休眠窗口（`state = idle_unstarted`，如 5h 周期尚未起算）”**；优先路由至“已激活且距重置剩余时间最短”的节点，绝不误唤醒满额休眠账号。 |
| **R-05** | 多 Agent 接入一键配置助手 | P1 | 一键复制或自动写入主流 Agent 接入配置：包括 Codex CLI（`~/.codex/config.toml`）、Claude Code（`ANTHROPIC_BASE_URL`）、Gemini CLI 及通用 `OPENAI_BASE_URL` 环境变量。 |

### 3.4 桌面托盘交互与系统防护（Desktop UX & System）

| 需求编号 | 功能名称 | 优先级 | 需求详细描述 |
| :--- | :--- | :---: | :--- |
| **U-01** | 系统托盘微缩看板 | P0 | 常驻系统菜单栏/托盘；macOS 支持直接渲染微缩状态（如 `🏠 82%` 代表正在借用家里电脑且主窗口剩 82%），Windows / Linux 支持状态色环图标与悬停详情卡片。 |
| **U-02** | 出借端防休眠（Keep Awake） | P1 | 一键开启系统防待机（macOS `caffeinate` / Windows `SetThreadExecutionState` / Linux `systemd-inhibit`），防止人在公司时家里电脑睡眠断联。 |
| **U-03** | 企业合规提醒与在途呼吸灯 | P1 | 首次将路由切往远端设备（尤其是搭子外部设备）时弹出代码保密合规确认；有外部设备正在借用本机推理时，本机托盘显示微弱呼吸态与“当前谁在借用（如 `Work-Mac` 正在推理 ×1）”，支持随时一键掐断。 |
| **U-04** | 本地聚合贡献看板 | P2 | 仅在本地统计“累计帮自己/搭子挽救了多少次临期限流请求”（仅存请求次数与耗时计数，严禁记录任何 Prompt 或代码正文）。 |

---

## 4. 客户端界面与交互原型（UI Wireframe）

点击系统托盘弹出的**紧凑型无边框面板（Popover Window，建议尺寸 `370px × 560px`）**：

```text
+----------------------------------------------------------+
| ● 本地全协议网关  127.0.0.1:17890 [一键配 Agent] [☕][⚙️] |
+----------------------------------------------------------+
| 路由策略:  [ 手动指定 ]   [ 自动转移 ]   [● 临期优先 ]   |
+----------------------------------------------------------+
| 可用算力节点 (3 台在线 · 含 1 台搭子共享)           [↻]  |
|                                                          |
| +------------------------------------------------------+ |
| | 🏠 Home-PC (我的家里主力机)            [● 当前路由]  | |
| | P2P 直连 (11ms) · 住宅宽带出海正常                   | |
| | [Codex Pro]  5h [████████░░] 82% (🔥 38m 后重置)     | |
| |              周 [████████░░] 83% (周六 00:00 重置)   | |
| | [Claude Max] 5h [██████████] 100% (💤 窗口未激活)    | |
| +------------------------------------------------------+ |
|                                                          |
| +------------------------------------------------------+ |
| | 💻 Work-MacBook (本机 · 办公内网)        [点击切换]  | |
| | 未登录本地凭证 (零敏感文件落盘保护中)                | |
| +------------------------------------------------------+ |
|                                                          |
| +------------------------------------------------------+ |
| | 🤝 Alex-Studio (搭子共享 · 仅临期开放)   [点击借用]  | |
| | DERP 中继 (34ms) · 对方保留底线 25%                  | |
| | [Codex Pro]  5h [██████░░░░] 61% (🔥 22m 后重置可借) | |
| +------------------------------------------------------+ |
+----------------------------------------------------------+
| 本机出借策略: [ 锁定 ] [● 常规出借 (留15%) ] [ 仅临期 ]  |
| 当前借用状态: 空闲 (今日已代跑 42 次推理)                |
+----------------------------------------------------------+
```

---

## 5. 核心接口与通用数据结构契约（API Contracts）

### 5.1 跨节点内部接口（仅绑定于 `tsnet.Listener` 内存态虚拟网卡）

#### 1) 查询节点多渠道动态额度快照
- **路径**：`GET /internal/v1/status`
- **鉴权规则**：
  - 同 Tailnet 个人账号（`tsnet.WhoIs` 匹配同一 User ID）：默认放行（`IsPartner = false`）；
  - 跨账号好友共享（Tailscale Node Sharing）：由 WireGuard 端到端加密与 `tsnet.WhoIs` 原生鉴权放行（`IsPartner = true`，免配对口令），且调用方节点未被本机拉黑；出借主权（`lending_mode` / 留底 / 并发上限）与外发合规确认仍完整生效。
- **响应结构（多 Agent 渠道通用动态窗口模型）**：

```json
{
  "node_id": "em-home-pc",
  "hostname": "Home-PC",
  "owner_label": "我的家里主力机",
  "os": "windows",
  "app_version": "0.1.0",
  "upstream_network_healthy": true,
  "host_policy": {
    "lending_mode": "shared_with_reserve",
    "expiring_only_minutes": 60,
    "reserve_primary_pct": 15.0,
    "reserve_secondary_pct": 10.0,
    "active_streams": 1,
    "max_concurrent_streams": 2
  },
  "providers": [
    {
      "provider": "codex",
      "plan_type": "pro",
      "available_for_caller": true,
      "supported_protocols": ["responses", "openai_chat", "claude_messages"],
      "windows": [
        {
          "id": "primary_5h",
          "label": "5h 窗口",
          "state": "active",
          "remaining_pct": 82.0,
          "reset_at_unix": 1766566800
        },
        {
          "id": "secondary_7d",
          "label": "周限额",
          "state": "active",
          "remaining_pct": 83.5,
          "reset_at_unix": 1766880000
        }
      ],
      "telemetry_source": "passive_cpa_signal",
      "updated_at_unix": 1766564520
    },
    {
      "provider": "claude",
      "plan_type": "max",
      "available_for_caller": true,
      "supported_protocols": ["claude_messages", "openai_chat", "responses"],
      "windows": [
        {
          "id": "unified_5h",
          "label": "5h 窗口",
          "state": "idle_unstarted",
          "remaining_pct": 100.0,
          "reset_at_unix": 0
        }
      ],
      "telemetry_source": "active_poll",
      "updated_at_unix": 1766564100
    }
  ]
}
```

#### 2) 全协议流式推理转发入口
- **路径**：`ANY /internal/v1/proxy/*`（原样映射 `/v1/responses`、`/v1/messages`、`/v1/chat/completions`、`/v1beta/*` 等一切下游 Agent 路径与查询参数）
- **内部请求头**：
  - `X-EM-Source-Node: em-work-macbook`
  - `X-EM-Target-Provider: codex`（可选，显式指定目标消费渠道）
  - `X-EM-Timestamp` & `X-EM-Signature`（搭子配对鉴权）
- **内部捎带响应头（Piggyback Telemetry & Fast Reject）**：
  - 成功流式响应附带：`X-EM-Served-Provider: codex`、`X-EM-Primary-Remaining: 81.2`、`X-EM-Primary-Reset: 1766566800`。
  - 守卫拦截时立即返回 `HTTP 429` 或 `503`，附带 `X-EM-Reject-Reason`（`lending_locked` | `not_in_expiring_window` | `reserve_threshold_reached` | `max_concurrency_exceeded` | `upstream_rate_limited`），供借用端零等待切换下一节点。
- **超时与流控硬指标**：
  - 连接建立超时 `5s`；首包响应超时（TTFB）`180s`；流建立后不设总时长超时；
  - 强制 `FlushInterval = -1` 零缓冲实时透传 SSE；Failover 重试请求体缓冲上限 `32MB`（首包到达即刻释放清零）。

### 5.2 本地 UI 进程内绑定契约（Wails Go Bindings & Events）
采用 `Wails` 进程内 IPC 绑定，**不开启任何本地控制面 TCP 端口**（从物理层面杜绝本地端口冲突与网页跨站 CSRF 风险）：
- **前端直调 Go 绑定方法（`AppService`）**：
  - `GetMeshSnapshot() (*MeshSnapshot, error)`：获取本机及所有已发现 Tailnet 节点的实时链路、延迟与多渠道动态额度快照。
  - `SetRoutingPolicy(mode string, targetNodeID string, confirmExternal bool) error`：原子切换全局默认路由策略（`manual` / `failover` / `smart_burn`）与目标节点。
  - `SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error` / `ClearProviderRoutingPolicy(provider string) error` / `SetUnifiedRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error`：按渠道独立设置、单渠道还原或一键恢复全局统一路由（均遵循外部节点首次保密合规确认）。
  - `UpdateHostPolicy(policy HostPolicyConfig) error`：修改本机三档出借主权模式（`locked` / `shared_with_reserve` / `expiring_only`）、保留底线与防休眠开关。
  - `UpdateNetworkConfig(cfg NetworkProxyConfig) error`：热更新 AI 上游出站代理（`socks5://` / `http://`）、企业组网代理及搭子配对密钥。
  - `StartProviderOAuth(provider string) error` / `ApplyAgentConfig(agentType string) error`：拉起渠道 OAuth 登录及一键写入本地 CLI 配置。
- **Go 向前端实时推送事件（`EventsEmit`）**：
  - `mesh:peers_updated`：节点上下线或被动响应头额度发生跳变时实时推送刷新进度条；
  - `mesh:active_streams`：推送当前在途推理流计数与借用方节点名（驱动托盘呼吸灯动效）；
  - `mesh:failover_triggered`：发生限流/超时自动转移节点时触发界面提示与系统通知。

---

## 6. 安全、隐私与反风控红线（Non-Functional Requirements）

1. **物理网卡零暴露与办公机零凭证落盘**：
   - 本地网关默认严格硬编码绑定 `127.0.0.1`；跨机端口仅存在于 `tsnet` 用户态虚拟网卡内存中，同一办公 Wi-Fi 下的任何设备扫描不到开放端口。
   - 办公电脑可处于**纯借用无号模式（Zero-Credential Client Mode）**，本地磁盘不保存任何个人 AI 账号 Token 文件。
2. **原生住宅出口与并发限速防封号**：
   - 每个订阅凭证仅在其登录的归属设备上配合 `CLIProxyAPI` 的原生 `uTLS` 指纹向官方发起请求，保持日常固定住宅 IP 与设备指纹一致。
   - 出借端硬性限制单账号最大并发推理流（默认 `max_concurrent_streams = 2`，上限 `3`），避免多人/多任务突发高并发触发上游异常速率风控。
3. **零正文日志原则（Zero-Payload Logging）**：
   - 出借端与借用端均严禁在日志、统计或磁盘中记录任何对话 Prompt、代码片段、文件路径或模型输出内容，确保即使在熟人搭子互借场景下，出借方电脑也无法查看借用方的代码正文（内存流转发即焚）。

---

## 7. 研发里程碑与迭代计划（Roadmap）

### Milestone 1：Go 核心守护进程（`tsnet` + 内嵌 `CLIProxyAPI/v8` SDK）（Week 1）
- [ ] 初始化 Go 1.26+ 工程，验证同进程内嵌 `CLIProxyAPI/v8` SDK（绑定内部 `127.0.0.1:17892` + 共享 `coreauth.Manager` 内存直读 `Auth.Quota.Signals`）及本地 SOCKS5 出海代理配置。
- [ ] 集成 `tsnet` 实现两台设备免管理员权限组网、`em-*` 自动发现、`WhoIs` 同号互信及 `Pairing Secret` 搭子 HMAC 鉴权。
- [ ] 实现全协议透明网关（`:17890`）、`/internal/v1/status` 动态额度归一化接口、主权借用守卫（开关 + 15% 保留底线 + 并发锁）与 `/internal/v1/proxy/*` SSE 零缓冲透传。
- [ ] 在办公电脑使用 **Codex CLI** 与 **Claude Code** 完成跨网段借用家里电脑额度的端到端实测。

### Milestone 2：Wails + React 原生托盘客户端 MVP（Week 2 - 3）
- [ ] 搭建 `Wails + React + TypeScript + Tailwind CSS` 单二进制工程，实现系统托盘微缩百分比状态渲染与 `370×560` 无边框圆角悬浮窗（点击弹出、失焦收起）。
- [ ] 完成多渠道动态额度进度条卡片、OAuth 引导登录页、双代理配置页、搭子配对码生成页及“一键配置 Codex / Claude Code”助手，打通 Go 进程内方法绑定与实时事件推送。
- [ ] 联调一键热切节点、三档出借主权开关（`锁定` / `常规留底` / `仅临期`）及实时在途借用呼吸灯指示器。

### Milestone 3：智能路由、防休眠与多平台打包（Week 4）
- [ ] 实现 `32MB` 有界缓冲自动故障转移（Auto-Failover）与区分未激活窗口的“临期额度优先（Smart Burn）”调度器。
- [ ] 集成跨平台防系统休眠（Keep Awake）、首次外部节点切换保密确认弹窗与系统级限流转移通知。
- [ ] 配置 GitHub Actions 跨平台自动构建流水线，输出 macOS `.dmg`、Windows `.exe` 与 Linux 包。
