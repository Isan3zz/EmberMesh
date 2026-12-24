# EmberMesh 源码级接入技术规格与工程避坑手册（Tech Spec v1.0）

> **文档版本**：v1.0  
> **更新日期**：2026-12-24  
> **适用架构**：`Go 1.27.5`（要求 `1.26+`）+ `tailscale.com/tsnet`（`v1.106.8`）+ `github.com/router-for-me/CLIProxyAPI/v8`（`v8.1.37` SDK 免 Fork 内嵌）+ `Wails v3`（`v3.2.0` + React + TypeScript + Tailwind CSS 单进程单二进制）  
> **配套产品文档**：[PRD.md](./PRD.md)

---

## 1. 工程目录划分与编译依赖约束 (`go.mod` & Build Tags)

### 1.1 推荐单二进制项目目录结构

```text
embermesh/
├── main.go                     # Wails v3 应用入口：装配托盘、悬浮窗、Go 绑定服务与后台核心
├── go.mod
├── go.sum
├── build/                      # Wails v3 平台打包资源（macOS plist / Windows manifest / 图标）
├── frontend/                   # React + TypeScript + Tailwind CSS 托盘面板前端（//go:embed 打包）
│   ├── package.json
│   └── src/
└── internal/
    ├── app/                    # Wails 绑定服务层（AppService：状态聚合、事件推送、配置读写）
    ├── config/                 # EmberMesh 本地配置持久化（路由模式、出借守卫、双代理、黑名单）
    ├── mesh/                   # tsnet 生命周期、tshttpproxy 隔离、节点发现、Ping 探测、WhoIs/HMAC 鉴权
    ├── cpa/                    # CLIProxyAPI/v8 SDK 内嵌装配器 & 本机 /v8/management 回环客户端
    ├── quota/                  # 内存被动信号读取 + 低频主动查询 + QuotaNormalizer 动态窗口归一化
    ├── gateway/                # :17890 本地全协议网关、≤32MB 有界重试缓冲、:80 tsnet 守卫与反代
    └── keepawake/              # 跨平台防休眠（macOS caffeinate / Windows SetThreadExecutionState / Linux）
```

### 1.2 工具链版本锁定与裁剪编译参数

> [!IMPORTANT]
> **`go.mod` 版本兼容性红线（本机已核验锁定）**：
> 1. 本地已安装 **`Go 1.27.5`**（满足 `github.com/router-for-me/CLIProxyAPI/v8 v8.1.37` 的 `Go 1.26+` 要求，同时兼容 `tailscale.com v1.106.8` 与 `Wails v3.2.0`）。
> 2. 跨团队/CI 环境仍需避免拉取未发版的 `@main` 分支，固定使用 `go.mod` 中锁定的正式 Release Tag（`tailscale.com v1.106.8`、`CLIProxyAPI/v8 v8.1.37`、`wails/v3 v3.2.0`）。

为彻底阻断 `tsnet` 默认向官方 `log.tailscale.com` 上传后台日志，并显著压缩单二进制产物体积，所有 `go build` 与 `wails3 build` 命令必须固定附带以下官方特性裁剪 Tags：

```bash
# 生产与联调统一构建 Tags
go build -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./...
```

- `ts_omit_logtail`：编译期关闭 `buildfeatures.HasLogTail`，从代码路径上物理禁止创建 `logtail` 上报客户端与 `tailscaled.log.conf`。
- `ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient`：裁剪 AWS SDK、Kubernetes、Tailscale SSH、Taildrive 及内嵌 WebClient 等无关模块，通常可缩减数 MB 二进制体积。
- `tsnet` 仅使用用户态 `gVisor netstack` + `wireguard-go`，不会链接 `fyne.io/systray`，与 `Wails v3` 原生托盘零 CGO 符号冲突。

---

## 2. `tailscale.com/tsnet` 接入规范与源码级避坑

### 2.1 双通道代理物理隔离 (`tailscale.com/net/tshttpproxy`)

> [!WARNING]
> **国内家庭宽带绕路隐患**：`tailscale.com/net/tshttpproxy` 不仅读取 `HTTP_PROXY` / `HTTPS_PROXY`，在 Windows 与 macOS 上还会**自动读取系统注册表代理与 WPAD PAC**。若国内家用电脑（`Home-PC`）开启了系统级出海代理（如 `127.0.0.1:7890`），`tsnet` 会将控制面与 DERP 流量错误地塞进海外梯子，导致国内两台设备无法保持低延迟直连。

**标准做法**：必须在调用 `srv.Start()` / `srv.LocalClient()` **之前**注册自定义 `tshttpproxy.SetProxyFunc`，将“组网通道”与“AI 上游出海通道”彻底解耦：

```go
package mesh

import (
	"net/url"
	"strings"
	"sync/atomic"

	"tailscale.com/net/tshttpproxy"
)

var enterpriseMeshProxy atomic.Pointer[url.URL]

// InitMeshProxyIsolation 必须在 tsnet.Server.Start() 之前调用一次。
func InitMeshProxyIsolation(initialProxy string) error {
	if err := UpdateEnterpriseMeshProxy(initialProxy); err != nil {
		return err
	}
	return tshttpproxy.SetProxyFunc(func(_ *url.URL) (*url.URL, error) {
		// 未配置企业组网代理时强制返回 (nil, nil)，忽略 Windows/macOS 系统代理，确保国内宽带 100% 直连。
		return enterpriseMeshProxy.Load(), nil
	})
}

// UpdateEnterpriseMeshProxy 支持运行时热更新企业内网组网代理（传空字符串恢复直连）。
func UpdateEnterpriseMeshProxy(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		enterpriseMeshProxy.Store(nil)
		tshttpproxy.InvalidateCache()
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return err
	}
	enterpriseMeshProxy.Store(u)
	tshttpproxy.InvalidateCache()
	return nil
}
```

### 2.2 状态持久化与 GUI 非阻塞登录 (`LocalClient` + `WatchIPNBus`)

- **状态目录持久化**：固定 `Dir: filepath.Join(userConfigDir, "embermesh", "tsnet")`，保存 `tailscaled.state`，确保每次重启保持同一节点身份与 Tailscale 虚拟 IP，不在用户后台产生 `em-host-1`、`em-host-2` 等重复幽灵设备。
- **静默日志**：`Logf: logger.Discard`，避免向控制台倾倒海量 WireGuard / MagicSock 调试日志。
- **严禁在启动路径同步阻塞调用 `srv.Up(ctx)`**：在未登录状态下 `srv.Up(ctx)` 会持续阻塞直至浏览器授权完成。应通过 `srv.LocalClient()`（内部基于纯内存 `memnet` 管道，零操作系统 Socket 暴露）配合 `lc.WatchIPNBus` 异步驱动 GUI 状态机：

```go
func (m *Manager) Start(ctx context.Context) error {
	m.srv = &tsnet.Server{
		Hostname:   "em-" + sanitizeHostname(m.hostname),
		Dir:        filepath.Join(m.dataDir, "tsnet"),
		AuthKey:    m.cfg.TailscaleAuthKey, // 可为空：留空则自动触发浏览器交互登录
		ControlURL: m.cfg.ControlURL,       // 可为空：默认官方控制面，支持填私有 Headscale
		Logf:       logger.Discard,
		UserLogf:   func(format string, args ...any) {}, // 由 WatchIPNBus 接管登录 URL，不刷 stdout
	}

	// LocalClient() 内部会自动调用 srv.Start()，未登录时自动触发 StartLoginInteractive
	lc, err := m.srv.LocalClient()
	if err != nil {
		return err
	}
	m.lc = lc

	go m.watchStateLoop(ctx)
	return nil
}

func (m *Manager) watchStateLoop(ctx context.Context) {
	watcher, err := m.lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return
	}
	defer watcher.Close()

	var listenerStarted bool
	for {
		n, err := watcher.Next()
		if err != nil {
			return
		}
		if n.BrowseToURL != nil && *n.BrowseToURL != "" {
			m.emitEvent("mesh:login_required", *n.BrowseToURL)
		}
		if n.State == nil {
			continue
		}
		switch *n.State {
		case ipn.NeedsLogin:
			if st, err := m.lc.StatusWithoutPeers(ctx); err == nil && st.AuthURL != "" {
				m.emitEvent("mesh:login_required", st.AuthURL)
			}
		case ipn.Running:
			if !listenerStarted {
				listenerStarted = true
				go m.serveInternalListener(ctx) // 调用 m.srv.Listen("tcp", ":80")
			}
		}
	}
}
```

### 2.3 节点发现、P2P 打洞测速与专用流式 `http.Transport`

1. **发现与直拨虚拟 IP**：调用 `st, err := m.lc.Status(ctx)` 遍历 `st.Peer`，按 `strings.HasPrefix(peer.HostName, "em-")` 过滤 EmberMesh 节点。跨机发起状态查询与推理代理时，**直接使用 `peer.TailscaleIPs[0]` 构造 `http://<100.x.y.z>:80/internal/v1/...`**，避免用户未开启 MagicDNS 或主机重名被追加 `-1` 后缀导致的解析异常。
2. **主动触发 UDP 打洞与 RTT 探测**：
   ```go
   res, err := m.lc.Ping(pingCtx, peerIP, tailcfg.PingDisco)
   // res.Endpoint != "" 表示 P2P 直连建立成功；否则为 DERP 中继（区域码为 res.DERPRegionCode）
   // 延迟毫秒数：int(res.LatencySeconds * 1000)
   ```
3. **跨机流式专用 `http.Transport`**：不要直接复用 `srv.HTTPClient()`（其未设置长推理首包超时且默认允许压缩协商），应基于 `srv.Dial` 构造专用传输层：
   ```go
   meshTransport := &http.Transport{
       DialContext:           m.srv.Dial,
       DisableCompression:    true,              // 禁止透明 Gzip 解压/压缩，保障 SSE 零缓冲
       ResponseHeaderTimeout: 180 * time.Second, // 兼容高推理深度模型长思考 TTFB
       MaxIdleConnsPerHost:   16,
       IdleConnTimeout:       90 * time.Second,
   }
   ```
   *(连接建立超时 `5s` 通过每次拨号封装 `context.WithTimeout(ctx, 5*time.Second)` 注入 `DialContext` 单独约束，避免触发总请求超时中断长 SSE 流。)*

### 2.4 入站 `WhoIs` 与熟人搭子 HMAC 双重鉴权

在 `m.srv.Listen("tcp", ":80")` 挂载的入站中间件中，通过 `m.lc.WhoIs(r.Context(), r.RemoteAddr)` 精准识别个人设备与外部搭子设备：

```go
func (g *Guard) AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, err := g.lc.WhoIs(r.Context(), r.RemoteAddr)
		if err != nil || who == nil || who.Node == nil || who.UserProfile == nil {
			http.Error(w, "unauthorized peer", http.StatusForbidden)
			return
		}

		callerNodeID := who.Node.StableID
		callerName := who.Node.ComputedName
		callerLogin := who.UserProfile.LoginName

		// 1. 黑名单拦截（随时可单独吊销某台搭子设备权限）
		if g.isBlocked(string(callerNodeID)) {
			w.Header().Set("X-EM-Reject-Reason", "caller_blocked")
			http.Error(w, "caller blocked", http.StatusForbidden)
			return
		}

		// 2. 个人同账号非 Tag 设备：默认免密互信
		isOwnPersonalDevice := len(who.Node.Tags) == 0 && who.UserProfile.ID == g.selfUserID
		if !isOwnPersonalDevice {
			// 3. 跨账号 Tailscale Node Share（熟人搭子）或 Tagged AuthKey：强校验 Pairing Secret HMAC
			if err := g.verifyPairingHMAC(r); err != nil {
				http.Error(w, "invalid pairing signature", http.StatusUnauthorized)
				return
			}
		}

		ctx := withCallerIdentity(r.Context(), CallerIdentity{
			NodeID:    string(callerNodeID),
			NodeName:  callerName,
			LoginName: callerLogin,
			IsPartner: !isOwnPersonalDevice,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
```

- **HMAC 签名规则**：
  - 请求头 `X-EM-Timestamp`：Unix 秒级时间戳，允许 ±60 秒时钟偏移防重放；
  - 请求头 `X-EM-Signature`：`hex(HMAC-SHA256(pairingSecret, timestamp + "\n" + r.Method + "\n" + r.URL.Path))`。

---

## 3. `CLIProxyAPI/v8` SDK 零侵入内嵌规范

### 3.1 启动装配代码模板（规避 3 大初始化坑）

在同进程内启动 `cliproxy.Service` 绑定纯内部回环地址（`127.0.0.1:<internalPort>`），同时共享 `coreauth.Manager` 内存句柄：

```go
package cpa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"

	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

type EmbeddedEngine struct {
	Service         *cliproxy.Service
	CoreManager     *coreauth.Manager
	InternalPort    int
	InternalAPIKey  string
	InternalMgmtKey string
	ConfigPath      string
}

func NewEmbeddedEngine(baseDir string, upstreamAIProxyURL string) (*EmbeddedEngine, error) {
	cpaDir := filepath.Join(baseDir, "cpa")
	authDir := filepath.Join(cpaDir, "auths")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		return nil, err
	}

	port, err := pickFreeLoopbackPort(17892) // 优先 17892，冲突时回退系统分配空闲回环端口
	if err != nil {
		return nil, err
	}
	internalAPIKey := randomHex32()
	internalMgmtKey := randomHex32()

	cfg := &sdkconfig.Config{
		Host:           "127.0.0.1",
		Port:           port,
		AuthDir:        authDir,
		CommercialMode: true,  // 关闭高开销日志中间件
		LoggingToFile:  false, // 禁止落盘日志
	}
	cfg.SDKConfig.APIKeys = []string{internalAPIKey}
	cfg.SDKConfig.ProxyURL = upstreamAIProxyURL // 仅作用于 CPA 访问海外 AI 上游的 uTLS 拨号
	cfg.SDKConfig.RequestLog = false            // 严格落实零正文日志原则

	// 【避坑 1】CPA v8 默认开启 SSE 响应流 zstd/gzip 压缩，内嵌必须显式关闭（*bool 指针），防止编码器缓冲卡流
	disableCompression := false
	cfg.SDKConfig.ResponseCompression.Enabled = &disableCompression
	cfg.ServerResponseCompression.Enabled = &disableCompression

	// 关闭无关组件与后台 GitHub 管理面板静默下载
	cfg.Discovery.Enabled = false
	cfg.Plugins.Enabled = false
	cfg.RemoteManagement.AllowRemote = false
	cfg.RemoteManagement.DisableControlPanel = true

	// 【避坑 2】CPA 内部 watcher 启动时立刻对 configPath 挂 fsnotify，Build/Run 前必须先落盘
	cfgPath := filepath.Join(cpaDir, "cpa-config.yaml")
	if err := sdkconfig.SaveConfigPreserveComments(cfgPath, cfg); err != nil {
		return nil, fmt.Errorf("write initial cpa config: %w", err)
	}

	// 【避坑 3】手动构造共享 coreauth.Manager 时必须绑定 sdkAuth.GetTokenStore() 与 BaseDir
	tokenStore := sdkAuth.GetTokenStore()
	if setter, ok := tokenStore.(interface{ SetBaseDir(string) }); ok {
		setter.SetBaseDir(cfg.AuthDir)
	}
	coreMgr := coreauth.NewManager(tokenStore, nil, nil)

	svc, err := cliproxy.NewBuilder().
		WithConfig(cfg).
		WithConfigPath(cfgPath).
		WithCoreAuthManager(coreMgr).
		WithLocalManagementPassword(internalMgmtKey).
		Build()
	if err != nil {
		return nil, err
	}

	return &EmbeddedEngine{
		Service:         svc,
		CoreManager:     coreMgr,
		InternalPort:    port,
		InternalAPIKey:  internalAPIKey,
		InternalMgmtKey: internalMgmtKey,
		ConfigPath:      cfgPath,
	}, nil
}

func pickFreeLoopbackPort(preferred int) (int, error) {
	if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
		_ = ln.Close()
		return preferred, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func randomHex32() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
```

### 3.2 多渠道 GUI OAuth 登录与凭证管理（复用内部 `/v8/management`）

由于启动时传入了 `WithLocalManagementPassword(internalMgmtKey)`，EmberMesh 进程内直接通过回环调用 `http://127.0.0.1:<InternalPort>/v8/management/...`（携带请求头 `Authorization: Bearer <InternalMgmtKey>`）即可复用全套非阻塞 GUI OAuth 与凭证管理能力，无需自行维护各家回调服务：

| 业务动作 | 内部管理端点 | 请求参数 / 说明 |
| :--- | :--- | :--- |
| **发起多渠道非阻塞登录** | `POST /v8/management/oauth/auth-url` | Body: `{"provider": "codex" \| "claude" \| "antigravity" \| "copilot", "is_webui": true, "proxy_url": "..."}`<br>立即返回 `{"status": "ok", "url": "https://...", "state": "..."}`，CPA 自动在后台临时拉起对应回调监听（如 Codex `:1455`）。 |
| **轮询登录完成状态** | `GET /v8/management/oauth/status?state=<state>` | 前端每 1.5s 轮询直至成功落盘或超时，期间向用户展示“打开浏览器 / 复制链接”。 |
| **跨浏览器手动回调兜底** | `POST /v8/management/oauth/callback` | 若用户将登录链接复制到独立隐私浏览器且本地回调失败，允许直接粘贴回调 URL 提交完成换取 Token。 |
| **导入本机已有凭证** | `POST /v8/management/oauth/import` | 安全导入本机已有 `~/.codex/auth.json`，转为隔离目录托管。 |
| **热更新上游出海代理** | `PUT /v8/management/config/requests/proxy-url` | 修改全局 AI 出海代理并触发 CPA 内部热重载，无需重启进程。 |

### 3.3 混合双轨额度采集与 `QuotaNormalizer` 精确解析规则

```mermaid
flowchart LR
    REQ["推理响应返回 (CPA 内核)"] --> PASSIVE["轨道 1：内存直读 coreMgr.List() -> Auth.Quota.Signals"]
    IDLE["闲置巡检定时器 (≥10m + Jitter)"] --> APICALL["轨道 2：POST /v8/management/requests/api-call (自动注入令牌与代理)"]
    PASSIVE --> NORM["QuotaNormalizer 统一窗口归一化器"]
    APICALL --> NORM
    NORM --> SNAP["标准化 QuotaWindow[] 快照 (驱动托盘进度条 · Smart Burn · 15% 保留守卫)"]
```

#### 轨道 1：零开销内存被动读取 (`coreMgr.List()`)
遍历 `engine.CoreManager.List()` 获取每条 `*coreauth.Auth` 的 `auth.Quota.Signals`（`map[string]string`）与 `auth.Quota.ObservedAt`：

1. **Codex 动态窗口时长判定（严禁硬编码 `Primary == 5h`！）**：
   - 真实响应头中，`X-Codex-Primary-Window-Minutes` 可能为 `"300"`（5 小时），在某些套餐或限流态下也可能是 `"10080"`（7 天）。
   - 解析 `X-Codex-Primary-*` 与 `X-Codex-Secondary-*`（以及主动查询返回的 `limit_window_seconds`）时，必须按窗口时长动态归类：
     - `windowMinutes <= 360`（或 `limit_window_seconds <= 21600`）-> `id: "window_5h"`, `label: "5h 窗口"`；
     - `windowMinutes >= 1440`（或 `limit_window_seconds >= 86400`）-> `id: "window_7d"`, `label: "周限额"`；
   - `remaining_pct = max(0, 100.0 - used_percent)`；
   - 重置时间戳优先读 `X-Codex-*-Reset-At`（Unix 秒），缺失时用 `ObservedAt.Unix() + ResetAfterSeconds` 推算；
   - **未激活休眠态判定**：当 `used_percent == 0` 且无有效 `reset_at`（或 `reset_after_seconds <= 0`）时，标记 `state = "idle_unstarted"`，防止 Smart Burn 策略误唤醒满额休眠账号。

2. **Claude 被动限流信号解析**：
   - 读取 `Anthropic-Ratelimit-Unified-Status`、`Anthropic-Ratelimit-Unified-5h-Status`、`Anthropic-Ratelimit-Unified-7d-Status`（值为 `"allowed"` 或 `"rejected"`）及 `Anthropic-Ratelimit-Unified-Reset`（Unix 秒级时间戳）；
   - 一旦任意窗口出现 `"rejected"`，立即将该节点 Claude 通道标记为 `state = "exhausted"` 并记录 `reset_at_unix`，实现毫秒级熔断与故障转移。

#### 轨道 2：闲置低频主动查询（复用 CPA `api-call` 代理与刷新链路）
当某账号超过 `10 分钟`（叠加 0~120s 随机 Jitter）无活跃请求，或刚启动尚无被动信号时，调用 `POST http://127.0.0.1:<InternalPort>/v8/management/requests/api-call`：

- **Codex 主动查询请求体**：
  ```json
  {
    "auth_index": "<auth.Index>",
    "method": "GET",
    "url": "https://chatgpt.com/backend-api/wham/usage",
    "header": {
      "Authorization": "Bearer $TOKEN$",
      "ChatGPT-Account-Id": "<auth.Metadata.account_id>"
    }
  }
  ```
  *(CPA 会自动用对应账号最新有效 `access_token` 替换请求头中的 `$TOKEN$` 占位符，并在需要时自动刷新 Token 且严格复用该账号配置的 `proxy_url` 出站。)*

- **Claude 主动查询请求体**（用于补充精确 5h / 7d 剩余百分比）：
  ```json
  {
    "auth_index": "<auth.Index>",
    "method": "GET",
    "url": "https://api.anthropic.com/api/oauth/usage",
    "header": {
      "Authorization": "Bearer $TOKEN$"
    }
  }
  ```

---

## 4. 全协议透明网关转发与 Header 置换规范 (`:17890` -> `tsnet` -> `:17892`)

### 4.1 全路径路由与 WebSocket 降级守卫

- **本地入口 (`127.0.0.1:17890`) 与跨机内部入口 (`tsnet :80 /internal/v1/proxy/*`)** 均采用全协议透明流式转发，覆盖全部主流 Agent 路径：
  - OpenAI Responses & Chat：`/v1/responses`、`/v1/responses/compact`、`/v1/chat/completions`、`/v1/models`
  - Anthropic Claude Code：`/v1/messages`、`/v1/messages/count_tokens`
  - Google Gemini CLI：`/v1beta/*`
  - Codex 原生直连别名：`/backend-api/codex/*`
- **WebSocket 降级守卫**：在 `:17890` 入口若检测到 `Upgrade: websocket`（如新版 Codex CLI 尝试建长连接 `/v1/responses`），直接返回 `HTTP 426 Upgrade Required`（并在一键配置助手生成的 `~/.codex/config.toml` 中显式写入 `supports_websockets = false`），强制客户端走逐轮无状态 HTTP SSE，确保同一会话中途可在任意节点间无缝热切与 Failover。

### 4.2 入站到内嵌 CPA 前的 Header 净化与置换规则

出借端（或本机直连分支）在将请求通过 `httputil.ReverseProxy` 交由内嵌 CPA（`http://127.0.0.1:<InternalPort>`）执行之前，必须在 `Rewrite` / `Director` 中严格执行以下三步：

1. **剥离内部与压缩头**：
   - 删除所有 `X-EM-*` 内部控制头（`X-EM-Source-Node`、`X-EM-Timestamp`、`X-EM-Signature`、`X-EM-Target-Provider`）；
   - 删除 `Accept-Encoding`，防止任何中间环节触发压缩缓冲。
2. **置换本地占位鉴权头为内嵌 CPA 密钥**：
   - 统一覆写 `Authorization: Bearer <InternalAPIKey>`；
   - 若原始请求携带 `X-Api-Key`（Claude Code / 自定义 Provider）或 `X-Goog-Api-Key`（Gemini CLI），同步将其覆写为 `<InternalAPIKey>`。
3. **原样保留全部下游 Agent 特征指纹头**：
   - 严禁抹除 `User-Agent`、`Originator`、`Anthropic-Beta`、`Anthropic-Version`、`OpenAI-Beta`、`X-Codex-*`、`Session_id`、`Conversation_id` 等客户端识别头，确保目标节点内嵌 CPA 能准确识别下游是原生 Codex CLI 还是 Claude Code 并匹配正确的伪装与转换流水线。

### 4.3 流式零缓冲、有界重试与捎带额度回传

- **零缓冲反代配置**：所有 `httputil.ReverseProxy` 实例强制设置 `FlushInterval: -1`，保证每个 SSE `data:` 帧即时刷盘至客户端。
- **32MB 有界重试缓冲（仅借用端 Failover 模式启用）**：
  - 收到请求时最多预读 `32 MiB` 请求体至可复用内存缓冲区（超过 `32 MiB` 的超大请求自动降级为单次直通流，禁止重试防 OOM）；
  - 仅在目标节点连接超时（`>5s`）、守卫返回 `429/503` 或上游首包前限流时复读缓冲切换下一节点；
  - 一旦收到上游 `200 OK` 首字节响应头并开始向本地 Agent 写回数据，**立即释放清零该缓冲区引用**。
- **响应头捎带回传（Piggyback Telemetry）**：
  - 出借端 `ModifyResponse` 在返回 `200 OK` 时附带最新内存额度快照：`X-EM-Served-Provider`、`X-EM-Primary-Remaining`、`X-EM-Primary-Reset`；
  - 若请求被主权守卫拦截，返回 `429` 或 `503` 并附带 `X-EM-Reject-Reason`（`lending_locked` | `not_in_expiring_window` | `reserve_threshold_reached` | `max_concurrency_exceeded` | `caller_blocked`），借用端收到后直接零等待切换备用节点。

---

## 5. `Wails v3` 原生托盘悬浮窗挂载模板

基于 `github.com/wailsapp/wails/v3/pkg/application`，通过 `AttachWindow` 实现零浏览器依赖的跨平台菜单栏/托盘悬浮窗（左键点击居中弹出、失焦自动隐藏、右键菜单退出）：

```go
package main

import (
	"embed"
	"log"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/tray_icon.png
var trayIcon []byte

func main() {
	app := application.New(application.Options{
		Name: "EmberMesh",
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			// 仅常驻菜单栏，不在 macOS Dock 栏显示应用图标
			ActivationPolicy: application.ActivationPolicyAccessory,
		},
		Services: []application.Service{
			application.NewService(NewAppService()), // 绑定 Go 方法供 React 直接调用
		},
	})

	popover := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:         "EmberMesh",
		Width:         370,
		Height:        560,
		Frameless:     true,
		AlwaysOnTop:   true,
		Hidden:        true,
		DisableResize: true,
		Mac: application.MacWindow{
			InvisibleTitleBar: true,
		},
		Windows: application.WindowsWindow{
			HiddenOnTaskbar: true, // Windows 弹窗时不产生底部任务栏图标
		},
		URL: "/",
	})

	systray := app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		systray.SetTemplateIcon(trayIcon)
		systray.SetLabel(" 🏠 82%") // 随额度事件动态刷新菜单栏文字
	} else {
		systray.SetIcon(trayIcon)
	}

	// 将无边框小窗锚定到托盘图标，自动计算多屏坐标与失焦隐藏
	systray.AttachWindow(popover).
		WindowOffset(5).
		WindowDebounce(200 * time.Millisecond)

	menu := app.NewMenu()
	menu.Add("打开面板").OnClick(func(_ *application.Context) { popover.Show() })
	menu.AddSeparator()
	menu.Add("退出 EmberMesh").OnClick(func(_ *application.Context) { app.Quit() })
	systray.SetMenu(menu)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
```

---

## 6. 编码与联调红线核对表（8 项必检 Checklist）

> [!TIP]
> 在 Milestone 1 核心代码提交与跨机联调前，逐项核对以下 8 条源码级红线：

- [ ] **Go 版本与依赖 Tag**：确认本地与 CI 工具链为 `Go 1.27.5`（最低 `1.26+`），`go.mod` 锁定正式版 `tailscale.com v1.106.8`、`CLIProxyAPI/v8 v8.1.37`、`wails/v3 v3.2.0`。
- [ ] **禁止 Tailscale 日志外传**：构建脚本已包含 `-tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"`，且 `tsnet.Server.Logf = logger.Discard`。
- [ ] **双通道代理物理隔离**：`tshttpproxy.SetProxyFunc` 在 `tsnet.Start()` 前完成注册，验证家里 Windows 开启系统 Clash 代理时，`tsnet` 仍走国内直连不绕道海外；同时 CPA SDK 的 `ProxyURL` 独立走本地 SOCKS5/HTTP 出海。
- [ ] **GUI 非阻塞组网**：未在主线程调用阻塞式 `srv.Up(ctx)`，而是由 `LocalClient` + `WatchIPNBus` 异步推送登录 URL 并监听 `ipn.Running`。
- [ ] **关闭 CPA 流式压缩与正文日志**：已显式设置 `ResponseCompression.Enabled = false`、`CommercialMode = true`、`RequestLog = false`、`DisableControlPanel = true`，且启动前已落盘初始 `cpa-config.yaml`。
- [ ] **正确共享 `coreauth.Manager`**：已使用 `sdkAuth.GetTokenStore()` + `SetBaseDir(authDir)` 初始化 `coreMgr` 并注入 `Builder.WithCoreAuthManager(coreMgr)`。
- [ ] **Codex 窗口动态识别 + Claude 双轨互补**：`QuotaNormalizer` 严格按 `Window-Minutes` / `limit_window_seconds` 动态区分 5h 与 7d 窗口，绝不硬编码 `primary == 5h`，并正确区分 `idle_unstarted` 与 `active`。
- [ ] **全路径透传与鉴权头置换**：验证 `:17890` 拦截 WebSocket 降级回 HTTP SSE，进入 `:17892` 前正确置换 `internalAPIKey` 并保留 `Anthropic-Beta` / `User-Agent` / `X-Codex-*` 指纹头，反向代理全程 `FlushInterval = -1`。
