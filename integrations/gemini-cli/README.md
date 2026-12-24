# Gemini CLI 接入指南

## 1. 配置本地透明网关环境变量

- **Bash / Zsh**：
  ```bash
  export GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:17890"
  export GEMINI_API_KEY="embermesh-local"
  ```
- **Windows PowerShell**：
  ```powershell
  $env:GOOGLE_GEMINI_BASE_URL = "http://127.0.0.1:17890"
  $env:GEMINI_API_KEY = "embermesh-local"
  ```

EmberMesh 会透明透传 `/v1beta/*` 路径及流式 SSE 响应。

## 2. 接入内置 MCP 看板与切号工具（可选）

将 [settings.json.example](./settings.json.example) 中的 `mcpServers.embermesh` 合并到 `~/.gemini/settings.json`。
