# Antigravity (AGY) 桌面端原生侧边栏插件

本目录是一个开箱即用的 **Antigravity (AGY) Plugin + MCP App**，通过内置零依赖 Stdio 桥接脚本（`mcp-bridge.mjs`）连接本机 EmberMesh MCP 端点（`http://127.0.0.1:17890/mcp`），支持在 AGY **右侧边栏（`aux_pane`）** 与 **左侧边栏（`global`）** 实时查看当前消耗的是本机还是远端机额度、每台设备的 5h/周剩余百分比、最近请求流水，并支持一键切节点或锁死出借。

- **自动静默唤醒**：通过客户端「一键写入」安装时会自动生成 `bridge_config.json`；当 AGY 打开看板且本地 `embermesh` 尚未运行时，桥接脚本会自动以 `--silent` 模式拉起托盘服务并无缝重连。
- **离线容错兜底**：即使手动复制插件且尚未启动客户端，面板也会展示友好的离线状态卡片与 2 秒自动重连，而非弹出底层 TCP `connectex` 报错。

## 安装方式

- **方式一（推荐）**：在 EmberMesh 客户端点击顶栏 **`配Agent`** -> **「AGY 桌面端」一键写入**（支持自动唤醒）。
- **方式二（手动复制）**：将本目录完整复制到 `~/.gemini/config/plugins/embermesh/`（Windows 为 `%USERPROFILE%\.gemini\config\plugins\embermesh\`）。

安装后，在 AGY 桌面端右侧边栏的 **`+` 菜单** 点击 **`EmberMesh`** 即可打开实时监控看板。

> **关于流量边界的说明**：Antigravity 官方内置模型（Neon / Carbon / Hydrogen）走 Google 原生直连通道，未在设置中开放自定义 `BASE_URL`；本插件提供 AGY 内的实时算力网监控与节点控制。若希望在 AGY 中通过 OpenAI/Claude 兼容协议调用 `http://127.0.0.1:17890/v1`，可搭配自定义模型桥接插件；反过来，也可在 EmberMesh 中登录 Antigravity / Codex / Claude 账号供 Codex、Claude Code、Cursor 等客户端跨机借用。
