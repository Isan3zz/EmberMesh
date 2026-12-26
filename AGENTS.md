# AGENTS.md

本文件约束所有在本仓库中工作的 AI 编程助手（及人类贡献者）。动手前请先完整阅读。

## 核心原则

1. **简单、成熟优先**：优先选择简单、业界成熟、已被验证的方案；避免过度设计，不为假想中的未来需求预留抽象。
2. **不重复造轮子**：优先复用项目已有的代码、依赖与能力；标准库或现有依赖能解决的问题，不引入新依赖、不自行实现。
3. **先调研，后动手**：修改或新增任何内容之前，先检查项目现有的代码、依赖（`go.mod`）和文档（`docs/`），确认是否已有可复用的实现或既定约定。
4. **模块清晰、职责单一**：每个包 / 文件 / 函数只负责一件事；新功能放在职责匹配的现有模块中，不随意新建平行模块或“工具大杂烩”包。
5. **面向长期维护**：架构决策以长期可维护性为准，避免只解决眼前问题的临时方案（hack、硬编码绕过、复制粘贴式补丁）。确需临时方案时，必须注释说明原因与后续收敛计划。
6. **理解后再改、小范围改动**：修改前先读懂现有实现及其调用方；尽量做最小必要改动，不顺手重构无关代码，确保已有功能稳定。

## 工作流程

1. **理解现状**
   - 仓库已建立 CodeGraph 索引时（存在 `.codegraph/`），优先用 `codegraph_explore` / `codegraph explore` 定位代码与调用链；否则用 `rg` 搜索。
   - 阅读相关文档：`docs/PRD.md`、`docs/TECH_SPEC.md`、`docs/AGENTS_GUIDE.md`，以及 `docs/` 下与任务相关的其他文档。
   - 确认要改动的函数 / 接口的所有调用方与对应测试。
2. **确定方案**
   - 先列出可复用的现有能力（如 `internal/app.AppService`、`internal/gateway`、`internal/ui`、`internal/config`、`internal/quota`）。
   - 只在现有能力确实无法满足时才新增代码；引入新依赖需说明理由（必要性、成熟度、维护状态、是否纯 Go）。
3. **实施改动**
   - 保持现有代码风格、命名与目录结构；公共接口变更需同步所有调用方。
   - 不修改与任务无关的文件；不删除看似无用但不确定用途的代码，先确认。
4. **验证**
   - 修改后运行相关测试，提交前运行全量测试（见下方命令）；新增行为需补充单元测试。
   - 行为或接口变化时，同步更新 `docs/` 中对应文档。

## 项目硬性约束

- **技术栈**：纯 Go 单 `go.mod`，UI 使用 `github.com/vivaui/viva`；不引入 WebView / Electron / Node.js 运行时依赖。
- **双形态共享内核（极简托盘 ↔ Studio 工作台）**：本仓库采用“一核双形态”架构——极简托盘模式（`embermesh` / `embermesh-node`）与多 Agent 工作台（`embermesh-studio`，见 `docs/PRD_WORKBENCH.md`、`docs/TECH_SPEC_WORKBENCH.md`）并非完全独立，两者共享 `internal/config`、`internal/gateway`、`internal/app`、`internal/quota`、`internal/mesh`、`internal/cpa` 及 `internal/ui` 共享组件。开发或修改任一形态的底层配置、路由优先级、鉴权、控制面或共享 UI 组件时，必须评估是否需要同时支持或兼容另一形态（如配置向后兼容、路由覆盖优先级、Attach 附着共存），避免改一端影响另一端。
- **CGO**：Windows / Linux 保持 `CGO_ENABLED=0` 可构建；不引入需要 CGO 的依赖。
- **Tailscale 裁剪标签**（构建与测试必须携带）：
  ```bash
  -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient"
  ```
- **隐私红线**：网关、网格与日志中严禁记录 Prompt、代码、Diff 或模型回复正文；不新增任何遥测或云端上报。
- **不改用户全局配置**：除用户显式触发的“写入配置”功能外，不修改 `~/.codex/`、`~/.claude/`、`~/.gemini/` 下的全局配置文件。
- **安全**：本地服务仅绑定 `127.0.0.1`；涉及鉴权、令牌、合规确认的逻辑改动必须附带测试。

## 常用命令

```bash
# 全量测试
go test -v -tags "ts_omit_logtail,ts_omit_aws,ts_omit_kube,ts_omit_ssh,ts_omit_drive,ts_omit_webclient" ./internal/...

# 或使用 Taskfile
task test
```

## 禁止事项

- 为单一场景引入通用框架或多层抽象。
- 复制已有逻辑另起一份实现，而不是复用或抽取。
- 未阅读现有实现就重写模块。
- 在一次改动中混入无关的重构、格式化或依赖升级。
- 为通过测试而修改或删除测试断言（除非测试本身有误且已说明原因）。
