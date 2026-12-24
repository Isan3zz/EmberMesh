# Codex 桌面端 & Codex CLI 接入指南

Codex 桌面端与 Codex CLI 共用同一份配置文件 `~/.codex/config.toml`。

## 方式一：EmberMesh 客户端一键写入（推荐）

打开 EmberMesh 托盘面板 -> 点击顶栏 **`配Agent`**：
- **「Codex 桌面端 / CLI（全套路由 + MCP 插件）」**：自动备份原文件为 `config.toml.embermesh.bak`，写入 `[model_providers.embermesh]`（自动禁用 WebSocket 以便无状态跨机热切）与内置 `[mcp_servers.embermesh]`；
- **「Codex 桌面端（仅注入 MCP 看板插件）」**：仅追加 `[mcp_servers.embermesh]`，不改动你原有的 `model_provider`。

写入后**重启 Codex 桌面端**（或新开终端运行 `codex`）即可生效。

## 方式二：手动配置

参考同目录 [config.toml.example](./config.toml.example) 将配置段合并到 `~/.codex/config.toml`。

## 使用时如何实时看“本机额度 vs 远端机额度”？

1. 点击 EmberMesh 顶栏 **`◱` 迷你浮窗**，将 `288×78` 置顶胶囊条拖到 Codex 桌面端角落（🟢 绿 = 本机额度，🟠 橙 = 另一台自有机，🟣 紫 = 搭子机，推理时闪烁 `⚡推理中`）。
2. 在 Codex 对话中直接调用内置 MCP 工具（`embermesh_dashboard` / `embermesh_switch_route` / `embermesh_set_lending`）随时查询当前归属、余量或热切节点。
