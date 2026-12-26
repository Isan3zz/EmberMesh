# OpenCode / Cursor / Cline / Roo Code / Cherry Studio 接入指南

所有支持自定义 OpenAI 或 Anthropic Base URL 的编程 Agent 均可通过 EmberMesh 本地网关（`127.0.0.1:17890`）零改造接入。

## 通用端点信息

| 协议类型 | Base URL | API Key（默认本地免密） |
| :--- | :--- | :--- |
| **OpenAI Chat / Responses** | `http://127.0.0.1:17890/v1` | `embermesh-local` |
| **Anthropic Messages** | `http://127.0.0.1:17890` | `embermesh-local` |
| **Google Gemini** | `http://127.0.0.1:17890` | `embermesh-local` |

## 各客户端配置要点

- **OpenCode**：参考 [opencode.json.example](./opencode.json.example) 写入 `~/.config/opencode/opencode.json`。
- **Cursor**：在 `Settings -> Models -> Override OpenAI Base URL` 填入 `http://127.0.0.1:17890/v1`。
- **Cline / Roo Code**：API Provider 选择 `OpenAI Compatible`，Base URL 填 `http://127.0.0.1:17890/v1`，API Key 填 `embermesh-local`。
- **Cherry Studio**：新建自定义 OpenAI / Anthropic 提供商，API 地址填 `http://127.0.0.1:17890`。
