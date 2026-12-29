# Baby Agent Go

> 一个用 Go 从零手写的 AI Coding Agent，用于理解 Tool Calling、Agent Loop 与上下文管理的关键原理。

本项目在结构设计和教学思路上参考了 [baby-llm/baby-agent](https://github.com/baby-llm/baby-agent)。

---

## ⚠️ 重要说明

**这是一个学习 / 原型项目，不是生产级框架，不建议直接用于生产环境。**

它用于验证 Agent 的核心机制：LLM 调用、工具调度、循环控制、上下文管理。生产环境你需要自行补齐：错误重试、限流、鉴权、可观测性、沙盒隔离、Token 计费等。

---

## 📋 项目概览

### 核心特性

- **Tool Calling**: 内置原生工具 + MCP (Model Context Protocol) 工具支持
- **Agent Loop**: Reason → Act → Observe 闭环，自动判断何时调用工具、何时结束
- **流式输出**: 支持 LLM 响应的增量渲染到终端
- **上下文管理**: 历史截断 + Token 计数，避免超出 context window
- **MCP 集成**: 支持 Model Context Protocol，可扩展丰富的第三方工具
- **TUI 界面**: 基于 Bubble Tea 的交互式终端用户界面

### 技术栈

- **语言**: Go 1.26+
- **UI 框架**: Bubble Tea (charm.land/bubbletea)
- **LLM SDK**: OpenAI Go SDK v4
- **协议**: OpenAI Chat Completions API
- **工具协议**: MCP (Model Context Protocol)

---

## 🚀 快速开始

### 环境要求

- Go 1.26+
- 一个兼容 OpenAI Chat Completions 协议的 LLM API（DeepSeek / OpenAI / 本地 vLLM 均可）

### 安装依赖

```bash
go mod tidy
```

### 配置

#### 1. 环境变量配置

```bash
cp .env.example .env
```

编辑 `.env` 文件：

```env
OPENAI_BASE_URL=https://api.deepseek.com/v1
OPENAI_API_KEY=sk-your-api-key-here
OPENAI_MODEL=deepseek-chat
```

#### 2. MCP 服务器配置

编辑 `mcp-server.json`：

```json
{
    "filesystem": {
        "command": "npx",
        "args": [
            "-y",
            "@modelcontextprotocol/server-filesystem",
            "${workspaceFolder}"
        ]
    }
}
```

### 运行

#### 启动 Web 服务

```bash
go run .
```

#### 独立运行 RAG 索引和语义搜索

配置好 Embedding 和 pgvector 后，指定要索引的目录。该命令会将文件内容发送给配置的嵌入服务并更新索引。

```bash
go run ./cmd/rag -root ./agent -query "工具是如何调用的？"
```

#### 测试

```bash
go test ./...
```

---

## Agent 评测

从项目根目录运行。两种模式都使用现有的 Agent 循环和系统提示词，只提供内存中的 `read`、`write` 工具。每个用例从同一份模拟 README 开始，不加载个人记忆、技能或 MCP，也不执行 Shell。

```powershell
go run ./cmd/eval -mode mock
go run ./cmd/eval -mode real
```

- `mock` 是默认模式，离线回放预设回答，检查执行流程和评分规则。
- `real` 使用 `config.json` 的 `llm_providers.front_model`，会发送系统提示词、模拟任务和工具结果并消耗 Token。每个用例最多 4 轮，超时 90 秒。

用例见 [cmd/eval/main.go](cmd/eval/main.go)。报告以 JSON 输出，包含回答、调用顺序、模型轮数、Token 数和失败原因。模型未返回用量时 Token 数为 0。有用例失败时命令以非零状态退出。

比较提示词时，固定模型和工具，分别在修改前后运行 `real`。重点看修改文件的用例，即使最终文件正确，跳过写入前的读取也会失败。写入后可再读取一次进行验证。

## 本地指标和执行轨迹

运行 `go run .`，发送一条消息后，在 SSE 或消息列表中找到 `trace_id`。本地查询无需部署 Jaeger 或 Prometheus Server。

```powershell
Invoke-RestMethod http://localhost:8080/metrics
$traceId = '替换成消息的 trace_id'
Invoke-RestMethod "http://localhost:8080/api/trace/$traceId" | ConvertTo-Json -Depth 10
```

SQLite 的 `agent_traces` 表保存问题原文、每次模型和工具调用的事件及汇总，删除会话时一并清理。接口返回的起止时间为 Unix 毫秒，事件和汇总中的 Go Duration 为纳秒。指标保存在进程内，重启后重新累计。当前接口未做身份验证，请限制在可信网络内使用。

要查看 Span 树，先启动支持 OTLP/HTTP 的 Jaeger 或 Tempo，再在启动 Agent 前设置 `$env:OTEL_EXPORTER_OTLP_ENDPOINT = "http://localhost:4318"`。按服务名 `baby-agent` 或同一个 `trace_id` 查询。未配置时不会导出或保存原始 Span。

追踪模块参考了 study-baby-agent 的 ch11，相关许可见 [Apache 2.0](https://www.apache.org/licenses/LICENSE-2.0)。

## 📁 项目结构

```
baby-agent/
├── main.go              # 程序入口
├── agent/               # Agent 循环、系统提示词和工具提供者接口
├── cmd/eval/            # 离线回放与真实模型评测
├── cmd/rag/             # 独立索引与检索命令
├── mcp/                 # MCP 客户端和工具适配
├── rag/                 # 嵌入、检索与重排
├── index/               # 工作区索引
├── server/              # HTTP、SSE 和会话持久化
├── observe/             # 追踪和指标
├── frontend/            # Web 界面
├── context/             # 对话上下文
├── memory/              # 记忆管理
├── config/              # 配置管理
├── llm/                 # LLM 客户端封装
├── .env                 # 环境变量配置
├── mcp-server.json      # MCP 服务器配置
├── go.mod               # Go 模块定义
├── go.sum               # Go 依赖校验
├── README.md            # 项目文档
└── tool/                # 工具实现目录
    └── tool.go          # 工具接口定义
```

---

## 🛠️ 工具系统

### 原生工具

| 工具 | 说明 | 安全等级 |
|------|------|----------|
| `shell` | 优先在 Docker 中执行 sh，回退到本机时 Windows 使用 PowerShell 7，其他系统使用 sh | 🔴 危险 |
| `read` | 读取文件内容 | 🟢 安全 |
| `write` | 创建/覆盖文件 | 🟡 谨慎 |
| `edit` | 精确替换文件片段 | 🟡 谨慎 |

### MCP 工具

通过 `mcp-server.json` 配置，支持丰富的第三方工具：

- **文件系统工具**: 读写文件、目录操作
- **Git 工具**: 版本控制操作
- **数据库工具**: SQL 查询操作
- **网络工具**: HTTP 请求、API 调用
- **自定义工具**: 根据需求扩展

### 工具安全提示

- **`shell` 回退到本机时无沙盒隔离**：直接在宿主机上以当前用户权限执行命令
- **仅建议在本地开发环境使用**
- **生产环境应替换为 Docker / 远程执行方案**

---

## ⚙️ 配置说明

### 环境变量

| 变量名 | 说明 | 默认值 |
|--------|------|--------|
| `OPENAI_BASE_URL` | LLM API 地址 | `https://api.openai.com/v1` |
| `OPENAI_API_KEY` | API 密钥 | 必填 |
| `OPENAI_MODEL` | 模型名称 | `gpt-4o-mini` |
| `OPENAI_CONTEXT_WINDOW` | 上下文窗口大小 | `64000` |
| `OPENAI_MAX_STEPS` | 单轮最大步数 | `20` |
| `OPENAI_TEMPERATURE` | 采样温度 | `0.0` |

### 配置优先级

命令行参数 > 环境变量 > `config.json` > 默认值

---

## 🔄 Agent 工作流程

### 核心循环 (Agent Loop)

```
1. Reason (推理)
   └─ 分析用户输入和上下文
   └─ 决定是否需要调用工具

2. Act (行动)
   └─ 选择合适的工具
   └─ 执行工具并获取结果

3. Observe (观察)
   └─ 分析工具执行结果
   └─ 判断是否需要继续循环
   └─ 返回最终结果或继续推理
```

### 流式处理流程

1. **增量渲染**: 实时显示 LLM 推理过程
2. **工具调用**: 可视化展示工具执行过程
3. **错误处理**: 实时显示执行错误信息
4. **会话管理**: 自动维护上下文历史

---

## 🎮 TUI 功能

### 交互特性

- **实时流式输出**: 查看 LLM 推理过程
- **键盘快捷键**:
  - `Enter`: 提交输入
  - `Esc`: 取消当前流式输出
  - `Ctrl+C`: 退出程序
  - `↑/↓`: 上下滚动
  - `PageUp/PageDown`: 翻页
  - `Home/End`: 跳转到顶部/底部
- **命令支持**:
  - `/clear`: 清空会话历史

### 界面元素

- **标题栏**: 显示程序名称和当前模型
- **内容区**: 显示对话历史和工具调用
- **输入区**: 用户输入框
- **状态栏**: 显示快捷键和操作提示
- **通知区**: 显示系统消息

---

## 🔧 开发指南

### 添加新工具

1. 实现 `tool.Tool` 接口：

```go
type MyTool struct{}

func (t *MyTool) ToolName() string {
    return "my_tool"
}

func (t *MyTool) Info() openai.ChatCompletionToolUnionParam {
    return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
        Name:        "my_tool",
        Description: openai.String("My custom tool description"),
        Parameters: map[string]any{
            "type": "object",
            "properties": map[string]any{
                "input": map[string]any{"type": "string"},
            },
        },
    })
}

func (t *MyTool) Execute(ctx context.Context, argumentsInJSON string) (string, error) {
    // 实现工具逻辑
    return "执行结果", nil
}
```

2. 在 `main.go` 中注册工具：

```go
runner := agent.New(modelConfig, systemPrompt, []tool.Tool{
    shellTool,
    tool.NewReadTool(),
    tool.NewWriteTool(),
    tool.NewEditTool(),
    &MyTool{}, // 添加新工具
}, providers, contextEngine, metrics)
```

### 添加 MCP 服务器

1. 在 `mcp-server.json` 中添加配置：

```json
{
    "my_server": {
        "command": "npx",
        "args": ["-y", "my-mcp-server"],
        "env": {
            "API_KEY": "${env:API_KEY}"
        }
    }
}
```

2. 系统会自动连接并加载可用工具

---

## 📈 开发路线图

| 阶段 | 内容 | 状态 |
|------|------|------|
| 1 | LLM 基础调用（非流式） | ✅ |
| 2 | Tool Calling + Agent Loop | ✅ |
| 3 | 流式输出 / 终端增量渲染 | ✅ |
| 4 | MCP 工具集成 | ✅ |
| 5 | TUI 交互界面 | ✅ |
| 6 | 上下文管理（截断 + 摘要） | 🚧 |
| 7 | 安全防护（人工确认 / Docker 隔离） | ⬜ |
| 8 | 持久化记忆 | ⬜ |
| 9 | 可观测性（日志、指标） | ⬜ |

---

## ⚠️ 已知限制

### 安全限制

- **`shell` 本机模式无沙盒隔离**：直接在宿主机执行，仅适合本地开发
- **无人工确认**：危险工具调用直接执行，没有交互式确认
- **无权限控制**：所有工具以当前用户权限运行

### 功能限制

- **无持久化记忆**：每次启动都从空历史开始
- **无 Token 用量统计**：不统计 token 消耗和费用
- **无重试机制**：LLM API 调用失败直接返回错误
- **上下文截断策略简单**：采用"保留最近 N 条消息"策略

### 性能限制

- **无并发控制**：单线程处理，不支持并发请求
- **无资源限制**：无内存、CPU 使用限制
- **无超时控制**：部分操作可能长时间阻塞

---

## 🤝 贡献指南

欢迎提交 Issue 和 Pull Request！

### 开发环境设置

1. 克隆项目
2. 安装 Go 1.26+
3. 运行 `go mod tidy`
4. 配置环境变量
5. 运行测试套件

### 代码风格

- 遵循 Go 标准代码风格
- 添加适当的注释和文档
- 确保测试覆盖率

---

## 📄 许可证

MIT License

---

## 🔗 相关资源

### 核心概念

- [OpenAI Tool Calling](https://platform.openai.com/docs/guides/function-calling)
- [Model Context Protocol (MCP)](https://modelcontextprotocol.io/)
- [Baby Agent](https://github.com/baby-llm/baby-agent) - 参考项目
- [Bubble Tea](https://github.com/charmbracelet/bubbletea) - TUI 框架

### 工具和服务器

- [MCP Filesystem Server](https://github.com/modelcontextprotocol/server-filesystem)
- [MCP Git Server](https://github.com/modelcontextprotocol/server-git)
- [OpenAI API Documentation](https://platform.openai.com/docs/api-reference)

---

## 🙏 致谢

感谢以下项目和贡献者：

- [baby-llm/baby-agent](https://github.com/baby-llm/baby-agent) - 教学参考
- [charmbracelet/bubbletea](https://github.com/charmbracelet/bubbletea) - TUI 框架
- [openai/openai-go](https://github.com/openai/openai-go) - LLM SDK
- [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) - MCP SDK
