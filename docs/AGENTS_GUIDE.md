# 多 Agent 接入与实时额度归属指南（Multi-Agent Integration Guide）

EmberMesh 将本地全协议透明网关（`http://127.0.0.1:17890`）与只读实时状态端点（`GET /_embermesh/status`）融合在同一单二进制进程内，不同编程 Agent 用户可以按需选择最顺手的接入方式。

## 支持矩阵（Agent Matrix）

| Agent 客户端 | 协议入口 | 流量路由接入 | 推荐的“本机 vs 远端额度”实时查看方式 | 配置目录 |
| :--- | :--- | :--- | :--- | :--- |
| **Codex 桌面端 & CLI** | `/v1/responses`（禁 WS） | GUI 一键写入 `~/.codex/config.toml` | **`◱` 迷你置顶浮窗** + 主面板实时流水 | [integrations/codex](../integrations/codex/) |
| **Claude Code** | `/v1/messages` | GUI 一键写入 `~/.claude/settings.json` | **终端底部原生 `statusLine`** + 迷你浮窗 | [integrations/claude-code](../integrations/claude-code/) |
| **Gemini CLI** | `/v1beta/*` | `GOOGLE_GEMINI_BASE_URL` | 迷你浮窗 + 主面板实时流水 | [integrations/gemini-cli](../integrations/gemini-cli/) |
| **OpenCode / Cursor / Cline / Roo Code / Cherry Studio** | `/v1/chat/completions` & `/v1/responses` | 自定义 OpenAI Base URL | 迷你浮窗 + 托盘色点 | [integrations/opencode-cursor-cline](../integrations/opencode-cursor-cline/) |

---

## 为什么不往 LLM 回复正文里强插 `[来自 Home-PC]`？

向模型回复正文强行注入提示文本会进入 Agent 对话历史，直接导致：
1. OpenAI / Anthropic **Prompt Cache 缓存失效**（成本与首字延迟飙升）；
2. 破坏严格依赖 JSON / XML / Diff 格式的 Tool Calling 与补丁应用。

因此 EmberMesh 采用 **4 层零污染实时归属体系**（全链路零正文日志）：
1. **迷你置顶悬浮胶囊（`◱`，`292×72`）**：按住拖动到任意桌面端或终端角落，🟢 绿 = 本机额度、🔵 蓝 = 另一台自有机、🟣 紫 = 搭子机，推理时实时闪烁 `⚡推理中`；
2. **主面板归属横幅 + 最近 15 次请求流水**：展开即可逐条核对每次请求的时间、节点归属、模型名与耗时；
3. **终端原生状态栏集成**：通过本地只读 `GET /_embermesh/status` 驱动 Claude Code 底部 `statusLine` 实时显示当前额度归属；
4. **系统托盘色点 + 诊断响应头**：本地网关响应附带 `X-EmberMesh-Node` 与 `X-EmberMesh-Quota-Source`（`local` / `remote-own` / `remote-partner`）。

---

## 从旧版本升级：清理已移除的 MCP / AGY 插件

内置 `/mcp` 服务与 Antigravity（AGY）侧边栏插件已移除，网关对 `/mcp` 请求统一返回 `410 Gone`（不会再转发至本机或远端上游）。EmberMesh 不会自动修改你的全局 Agent 配置，如曾接入过请手动清理：

- **AGY 插件**：删除 `~/.gemini/config/plugins/embermesh/` 整个目录（其中 `bridge_config.json` 的 `autoStart` 会在 AGY 启动时尝试拉起 EmberMesh）；
- **Codex**：在 EmberMesh 中重新执行一次「一键接入 Codex」即可自动删除旧的 `[mcp_servers.embermesh]`，或手动删除该段；
- **Claude Code**：执行 `claude mcp remove embermesh`；
- **Gemini CLI**：从 `~/.gemini/settings.json` 删除 `mcpServers.embermesh`；
- **OpenCode / Cursor**：从 `opencode.json` 的 `mcp.embermesh` 或 Cursor `Settings -> MCP` 中删除 EmberMesh 条目。
