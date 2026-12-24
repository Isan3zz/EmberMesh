# 多 Agent 接入与实时额度归属指南（Multi-Agent Integration Guide）

EmberMesh 将本地全协议透明网关（`http://127.0.0.1:17890`）与内置 Streamable HTTP MCP 服务（`http://127.0.0.1:17890/mcp`）融合在同一单二进制进程内，不同编程 Agent 用户可以按需选择最顺手的接入方式。

## 支持矩阵（Agent Matrix）

| Agent 客户端 | 协议入口 | 流量路由接入 | 内置 MCP 插件 | 推荐的“本机 vs 远端额度”实时查看方式 | 配置目录 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Codex 桌面端 & CLI** | `/v1/responses`（禁 WS） | GUI 一键写入 `~/.codex/config.toml` | 一键写入 `[mcp_servers.embermesh]` | **`◱` 迷你置顶浮窗** + 对话内 MCP 工具 | [integrations/codex](../integrations/codex/) |
| **Antigravity (AGY) 桌面端** | MCP App UI (`aux_pane`) | 原生内置模型直连 Google，插件负责监控与切号 | GUI 一键安装至 `~/.gemini/config/plugins/embermesh/` | **AGY 右侧边栏原生 EmberMesh 实时看板** | [integrations/antigravity](../integrations/antigravity/) |
| **Claude Code** | `/v1/messages` | GUI 一键写入 `~/.claude/settings.json` | `claude mcp add --transport http` | **终端底部原生 `statusLine`** + 迷你浮窗 | [integrations/claude-code](../integrations/claude-code/) |
| **Gemini CLI** | `/v1beta/*` | `GOOGLE_GEMINI_BASE_URL` | `~/.gemini/settings.json` | 迷你浮窗 + MCP 工具 | [integrations/gemini-cli](../integrations/gemini-cli/) |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | `/v1/chat/completions` & `/v1/responses` | 自定义 OpenAI Base URL | Streamable HTTP `/mcp` | 迷你浮窗 + MCP 工具 + 托盘色点 | [integrations/opencode-cursor-cline](../integrations/opencode-cursor-cline/) |

---

## 为什么不往 LLM 回复正文里强插 `[来自 Home-PC]`？

向模型回复正文强行注入提示文本会进入 Agent 对话历史，直接导致：
1. OpenAI / Anthropic **Prompt Cache 缓存失效**（成本与首字延迟飙升）；
2. 破坏严格依赖 JSON / XML / Diff 格式的 Tool Calling 与补丁应用。

因此 EmberMesh 采用 **4 层零污染实时归属体系**（全链路零正文日志）：
1. **迷你置顶悬浮胶囊（`◱`，`288×78`）**：按住拖动到任意桌面端或终端角落，🟢 绿 = 本机额度、🟠 橙 = 另一台自有机、🟣 紫 = 搭子机，推理时实时闪烁 `⚡推理中`；
2. **主面板归属横幅 + 最近 15 次请求流水**：展开即可逐条核对每次请求的时间、节点归属、模型名与耗时；
3. **Agent 原生嵌入集成**：AGY 右侧边栏实时看板（每 2 秒自动轮询）、Claude Code 底部 `statusLine`、全生态通用 `/mcp` 工具（`embermesh_dashboard` / `embermesh_switch_route` / `embermesh_set_lending`）；
4. **系统托盘色点 + 诊断响应头**：本地网关响应附带 `X-EmberMesh-Node` 与 `X-EmberMesh-Quota-Source`（`local` / `remote-own` / `remote-partner`）。
