# Codex 桌面端 & Codex CLI 接入指南

Codex 桌面端与 Codex CLI 共用同一份配置文件 `~/.codex/config.toml`。

## 方式一：EmberMesh 客户端一键写入（推荐）

打开 EmberMesh 托盘面板 -> 点击顶栏 **`配Agent`** -> **「Codex 桌面端 / CLI」一键写入**：
自动备份原文件为 `config.toml.embermesh.bak`，并写入 `[model_providers.embermesh]`（自动禁用 WebSocket 以便无状态跨机热切）。

写入后**重启 Codex 桌面端**（或新开终端运行 `codex`）即可生效。

## 方式二：手动配置

参考同目录 [config.toml.example](./config.toml.example) 将配置段合并到 `~/.codex/config.toml`。

## 使用时如何实时看“本机额度 vs 远端机额度”？

点击 EmberMesh 顶栏 **`◱` 迷你浮窗**，将 `292×72` 置顶胶囊条拖到 Codex 桌面端角落（🟢 绿 = 本机额度，🔵 蓝 = 另一台自有机，🟣 紫 = 搭子机，推理时闪烁 `⚡推理中`），或直接打开 EmberMesh 主面板查看最近 15 次请求流水。
