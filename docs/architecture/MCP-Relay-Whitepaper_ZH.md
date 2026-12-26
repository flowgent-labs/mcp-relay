# MCP Relay 架构白皮书

| 说明 | 内容 |
| --- | --- |
| 范围 | VM 通信、宿主机命令、上游路由与产物交付 |
| 其他语言 | [English](MCP-Relay-Whitepaper.md) |

## 摘要与动机

MCP Relay 让 VM 内的 MCP 服务通过项目目录挂载调用宿主机白名单命令和命名 MCP 上游。Bridge 负责 HTTP 接入，server 负责宿主机执行。一份 server 可以发现多个项目并独立处理各自的队列。

## 接口与实现

### 1. 拓扑与角色

![MCP Relay 架构图](assets/mcp-relay-architecture.svg)

| 角色 | 职责 |
| --- | --- |
| MCPFather | 接收 OpenCode 等客户端的工具调用，将虚拟工具请求转发给 Bridge，并可将返回的产物复制到自己的工作目录。 |
| `mcp-relay-bridge`（文件 Bridge） | 接收 HTTP 上的 JSON-RPC 2.0 请求，将请求追加到队列并按 ID 返回响应。 |
| `mcp-relay-server` | 发现配置的邮箱和直接子项目的对应邮箱，为每条活跃队列维护一个 worker，并发布响应和产物。 |

宿主机项目或包含多个仓库的父目录挂载为 VM 的 `/workspace`。Bridge 在该目录写入 `.cache/app.log`，server 读取宿主机对应文件，并在同一队列目录写入 `app.out`。两端读取同一份 `relay.yaml`。 [默认配置](../../config/relay.yaml)

### 2. 文件传输

| `.cache/` 下的文件 | 用途 |
| --- | --- |
| `app.log` | Bridge 追加写入的请求记录 |
| `app.out` | Server 追加写入的响应记录 |
| `app.idx` | Server 的请求字节偏移 |
| `app.out.idx` | Bridge 的响应字节偏移 |

请求和响应分别推进。Worker 按项目内队列顺序处理，写完响应后才提交请求偏移。读取端等到完整换行后推进。提交前崩溃可能重放有副作用的命令。Bridge 等待超时返回 HTTP 504 和 JSON-RPC 错误 `-32000`。

### 3. MCPFather 命令报文

MCPFather 将虚拟工具配置为 `kind: command`，并向 Relay 的 HTTP 入口转发 JSON-RPC 2.0 POST。以下示例显式允许 `direct-exec` 执行 `printf`。

```json
{
  "jsonrpc": "2.0", "id": "cmd-001", "method": "tools/call",
  "params": {
    "name": "direct-exec__report",
    "arguments": {
      "shell": "bash", "command": "printf", "args": ["relay ready\n"],
      "output": {"mode": "file", "path": "report.txt"}
    }
  }
}
```

命令执行器在宿主机项目目录中启动白名单程序并独立传参。Server 将命令输出写入邮箱的 `artifacts/` 目录，文件名包含请求 ID 和本地时间。宿主机路径和 VM 路径指向同一份文件。Windows 文件名使用 `+0800` 这类时区格式。扩展名取自 `output.path`，默认为 `.log`。

```json
{
  "jsonrpc": "2.0", "id": "cmd-001",
  "result": {"content": [], "structuredContent": {"exit_code": 0, "stderr": "", "artifact": {
    "host_path": "/srv/projects/.cache/artifacts/cmd-001_20261220T142300041+00:00.txt",
    "vm_path": "/workspace/.cache/artifacts/cmd-001_20261220T142300041+00:00.txt",
    "line_count": 1, "size_bytes": 12, "truncated": false, "next_cursor": null
  }}}
}
```

Bridge 按 ID 返回这条响应。MCPFather 可在 VM 中使用 `result.structuredContent.artifact.vm_path`。Inline 模式同时返回有限的 stdout 和 stderr。命令执行失败时使用 `error.data`，可发布的部分输出也会附带产物路径。

### 4. 上游 MCP 路由

Relay 按 `relayer.namespace_separator` 拆分 `params.name` 的首个前缀，从 `relayer.backends` 选择下一跳 Relay、上游 MCP 或本地命令。文件模式下，Bridge 通过共享邮箱跨沙箱传递完整请求和响应。CONNECT 模式下，宿主机 Relay 在同一个监听地址接收 MCP Streamable HTTP POST，并为配置允许的 HTTPS 目标建立 HTTP CONNECT 隧道。两种模式都保留原始 JSON-RPC ID。

每一跳只消费一个命名空间。默认用 `__` 分隔，例如 `relay-west__clickhouse-mcp__run_query` 到下一跳变为 `clickhouse-mcp__run_query`，最后由 ClickHouse MCP 接收 `run_query`。需要单下划线时可设置 `relayer.namespace_separator: "_"`。后端名不能包含当前分隔符，也不能以下划线结尾。协议元数据保留在 `_meta` 内。

Fold、agentgateway 和 ContextForge 可将 Relay 配置为上游，并使用各自的策略和审计控制。[核心报文流转](MCP-Relay-Whitepaper.md#core-request-flow) · [命名空间与互操作](MCP-Relay-Whitepaper.md#namespaces-and-interoperability)

## 安全考虑

限制共享目录的访问权限，并将 Bridge 监听在可信入口。白名单程序以宿主机账号权限运行。默认队列密钥保存在共享邮箱的 `.git/objects/k/relay.queue-key`。如需隔离队列和密钥的访问权限，单独配置共享密钥。产物文件依赖文件系统权限。

## 参考实现与验证

入口见 [Bridge](../../pkg/bridge/main.go)、[server](../../pkg/relay/server/main.go) 和[队列实现](../../pkg/transport/queue.go)。[测试命令](../../README.md#build-and-test)覆盖队列恢复、并发分发、上游路由与命令产物处理。
