# baby-agent-go

> 一个用 Go 从零手写的 AI Coding Agent，用于理解 Tool Calling、Agent Loop 与上下文管理的关键原理。

本项目在结构设计和教学思路上参考了 [baby-llm/baby-agent](https://github.com/baby-llm/baby-agent)。

---

## ⚠️ 重要说明

**这是一个学习 / 原型项目，不是生产级框架，不建议直接用于生产环境。**

它用于验证 Agent 的核心机制：LLM 调用、工具调度、循环控制、上下文管理。生产环境你需要自行补齐：错误重试、限流、鉴权、可观测性、沙盒隔离、Token 计费等。

---

## 快速开始

### 环境要求

- Go 1.21+
- 一个兼容 OpenAI Chat Completions 协议的 LLM API（DeepSeek / OpenAI / 本地 vLLM 均可）

### 配置

```bash
cp .env.example .env
cp config.example.json config.json
```

编辑 `config.json`，填入你的模型信息：

```json
{
  "base_url": "https://api.deepseek.com/v1",
  "api_key": "sk-xxx",
  "model": "deepseek-chat",
  "context_window": 64000
}
```

或者直接通过环境变量：

```bash
export OPENAI_BASE_URL="https://api.deepseek.com/v1"
export OPENAI_API_KEY="sk-xxx"
export OPENAI_MODEL="deepseek-chat"
```

### 运行

```bash
go run ./cmd/agent -q "请读取 README.md 并总结项目目标"
```

不带 `-q` 参数则进入交互模式：

```bash
go run ./cmd/agent
```

### 测试

```bash
go test ./...
```

---

## 核心特性

- **Tool Calling**：内置 `bash` / `read` / `write` / `edit` 四个基础工具
- **Agent Loop**：Reason → Act → Observe 闭环，自动判断何时调用工具、何时结束
- **流式输出**：LLM 响应增量渲染到终端（如已实现）
- **上下文管理**：历史截断 + Token 计数，避免超出 context window（如已实现）
- **可扩展工具**：`tool.Tool` 接口统一抽象，新增工具只需实现接口并注册

---

## 项目结构

暂时没有项目结构，后续添加

---

## 工具列表

| 工具 | 说明 | 是否危险 |
|---|---|---|
| `read` | 读取文件内容（支持指定行范围） | 否 |
| `write` | 创建 / 覆盖文件 | ⚠️ 是（会覆盖现有内容） |
| `edit` | 精确替换文件中的片段 | ⚠️ 是（修改现有文件） |
| `bash` | 执行 shell 命令 | ⚠️ **是（可执行任意命令）** |

**安全提示**：当前 `bash` 工具**没有沙盒隔离**，会直接在宿主机上以当前用户权限执行命令。仅建议在本地开发环境使用，不要在没有人工确认或容器隔离的情况下让 Agent 自主执行 `bash`。

---

## 配置说明

| 字段 | 说明 | 默认值 |
|---|---|---|
| `base_url` | LLM API 地址（OpenAI 兼容） | `https://api.openai.com/v1` |
| `api_key` | API Key，也可通过 `OPENAI_API_KEY` 环境变量提供 | — |
| `model` | 模型名称 | `gpt-4o-mini` |
| `context_window` | 模型上下文窗口大小（用于触发历史截断） | `64000` |
| `max_steps` | 单轮 Agent Loop 最大步数，防止无限循环 | `20` |
| `temperature` | 采样温度 | `0.0` |

配置优先级：命令行参数 > 环境变量 > `config.json` > 默认值。

---

## 已知限制

- **`bash` 无沙盒隔离**：直接在宿主机执行，仅适合本地开发；生产环境应替换为 Docker / 远程执行方案
- **无持久化记忆**：每次启动都从空历史开始，跨会话不保留上下文
- **无 Token 用量统计**：不统计每次调用的 token 消耗和费用
- **无重试机制**：LLM API 调用失败直接返回错误，没有指数退避重试
- **上下文截断策略较简单**：当前采用"保留最近 N 条消息"策略，未实现摘要压缩
- **无人工确认（Human-in-the-loop）**：危险工具调用（`write` / `edit` / `bash`）直接执行，没有交互式确认

---

## 开发路线

| 阶段 | 内容 | 状态 |
|---|---|---|
| 1 | LLM 基础调用（非流式） | ✅ |
| 2 | Tool Calling + Agent Loop | ✅ |
| 3 | 流式输出 / 终端增量渲染 | 🚧 |
| 4 | 上下文管理（截断 + 摘要） | ⬜ |
| 5 | 安全防护（人工确认 / Docker 隔离） | ⬜ |
| 6 | MCP 工具接入 | ⬜ |
| 7 | 持久化记忆 | ⬜ |

---

## 参考

- [baby-llm/baby-agent](https://github.com/baby-llm/baby-agent) — 从基础调用到复杂 Agent 的分章节教学仓库
- [OpenAI Chat Completions API](https://platform.openai.com/docs/api-reference/chat) — Tool Calling 协议参考

---

## License

MIT（或你实际使用的 License）
