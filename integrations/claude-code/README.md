# Claude Code 接入指南

## 1. 一键接入模型网关

打开 EmberMesh -> 顶栏 **`配Agent`** -> **Claude Code「一键写入」**（自动备份 `~/.claude/settings.json.embermesh.bak` 并合并写入 `ANTHROPIC_BASE_URL=http://127.0.0.1:17890`）。

## 2. 开启终端底部实时额度归属状态栏（`statusLine`）

将同目录的 [statusline.sh](./statusline.sh)（macOS / Linux）或 [statusline.ps1](./statusline.ps1)（Windows）复制到 `~/.claude/`，然后在 `~/.claude/settings.json` 中加入：

- **macOS / Linux**：
  ```json
  "statusLine": {
    "type": "command",
    "command": "bash ~/.claude/statusline.sh"
  }
  ```
- **Windows PowerShell**：
  ```json
  "statusLine": {
    "type": "command",
    "command": "pwsh -NoProfile -File ~/.claude/statusline.ps1"
  }
  ```

终端输入框正下方将常驻显示 `🔥 EmberMesh: 🏠 远端:Home-PC │ 本机0/远端12`（或 `💻 本机额度`），无需切出终端即可确认当前额度归属。

## 3. 接入内置 MCP 控制工具（可选）

```bash
claude mcp add --transport http embermesh http://127.0.0.1:17890/mcp
```
或直接参考 [mcp.json.example](./mcp.json.example)。
