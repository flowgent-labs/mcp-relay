# mcp-relay

`mcp-relay-proxy` 在 VM 或沙箱内接收 MCPFather 的 JSON-RPC POST。宿主机上的 `mcp-relay-server` 从共享目录取请求，调用上游 MCP 或执行白名单命令，然后将响应写回。两个程序均只依赖 Go 标准库。

| 路径 | 职责 |
| --- | --- |
| `mcp-relay-proxy/` | HTTP 接入、请求入队、按 ID 分发响应 |
| `mcp-relay-server/` | 请求消费和 JSON-RPC 路由 |
| `mcp-relay-server/internal/mcp/` | 上游 MCP Streamable HTTP 客户端 |
| `mcp-relay-server/internal/command/` | 命令白名单、进程管理、产物写入和统计 |
| `queue/`、`relay/` | 共享队列、JSON-RPC 类型和配置读取 |

## 配置共享目录

安装 Go 1.25 或更高版本。每个宿主机项目目录挂载到自己 VM 的 `/workspace`。一份 server 扫描宿主机项目根目录的直接子目录，每个 VM 运行一份 proxy。两端使用同一份配置。 [共享 YAML 示例](config/relay.example.yaml)

| 可选配置 | 显式路径示例 |
| --- | --- |
| `queue.inbox_root_on_host` | `C:\workspace\my-project\` |
| `queue.outbox_dir_on_vm` | `.cache/` |

例如宿主机的 `C:\workspace\my-project\alpha\.cache\` 对应 alpha VM 的 `/workspace/.cache/`。server 发现该目录的 `app.log` 后开始处理，陆续写入响应和消费偏移。本地开发时，如果没有 `/workspace`，proxy 使用当前工作目录作为项目根目录。宿主机根目录应存在，并允许 server 写入命令产物。非 Windows 宿主机可指定自己的绝对路径。

| 文件 | 写入方 | 读取方 |
| --- | --- | --- |
| `app.log` | proxy | server |
| `app.out` | server | proxy |
| `app.idx` | server | server |
| `app.out.idx` | proxy | proxy |
| `artifacts/` | server 写入 VM 可读副本 | VM |

文件传输层支持全双工。请求和响应各用一条独立的追加日志和消费偏移。proxy 等待某条响应时，仍可接收并写入新的请求，也可按 ID 交付其他等待中的响应。每条日志可类比 Kafka 中一个单分区 topic。RPC 由 VM 侧发起，宿主机 worker 按请求队列顺序逐条处理。 [Kafka 分区日志](https://kafka.apache.org/protocol/)

每个项目有独立的 worker 和字节偏移。项目间可以并行处理，同一项目按队列顺序消费。进程重启会恢复偏移，未写完的行等到收到换行符后才处理。server 写完响应后才提交请求偏移。若它在执行命令后、提交偏移前崩溃，同一条请求可能重放。停止两端后再归档或重置队列及其偏移文件。

共享目录写入权限应限定在可信调用方和两端进程。proxy 默认监听 VM 的回环地址，MCPFather 应连接该地址。通过网络转发该端口时，应在前置服务处验证调用者。

### 队列加密

密钥依次取非空环境变量 `MCP_RELAY_QUEUE_KEY`、配置项 `queue.encrypt_key`、项目本地 Git 的 `remote.origin.url`。两端从对应项目读取同一个 origin；无 origin 时使用明文队列。Git origin 通常是可见信息，敏感报文请通过环境变量为两端提供同一个随机密钥。

启用加密后，请求和响应各自按行使用 AES-256-GCM，并用 Base64 封装成 JSON 字符串。JSON-RPC ID、参数和返回内容都在密文中。外部 HTTP 报文和 `artifacts/` 继续使用各自的原有格式。读取遇到错误密钥、格式不符或密文校验失败时停在该行，保留原消费偏移。

首次启用、关闭加密或换密钥时，先让旧队列处理完毕并停止两端，再切换到新的共享目录，或将原来的两个队列和两个偏移文件一起移出共享目录。旧文件仍保留写入时的格式。

## 启动

内置默认值与 YAML 示例一致。两个程序默认查找当前目录的 `relay.yaml`，也可用 `-config` 指定同一份配置文件。存在非默认挂载路径或上游时，只需填写对应字段。

在宿主机启动 server。

```sh
go run ./mcp-relay-server
```

在 VM 内启动 proxy。

```sh
go run ./mcp-relay-proxy
```

server 依据 `queue.poll_interval` 扫描项目并轮询请求。proxy 可以用 `proxy.poll_interval` 覆盖轮询间隔，省略时继承 `queue.poll_interval`。YAML 支持缩进映射、行内列表和 `#` 注释。

MCPFather 向 `http://127.0.0.1:8080/` 发送 JSON-RPC POST。并发请求使用不同 ID，建议每条请求使用唯一 ID，包括重试。请求和响应中的单行 JSON 字节原样传递，多行 JSON 会在入队时压成一行。proxy 默认每 `500ms` 轮询，等待响应最多 `60s`。超时返回 HTTP 504 和 `-32000 / relay timeout`，宿主机任务继续受自身超时控制。合法通知入队后返回 HTTP 202。HTTP 请求体上限为 4 MiB。

## 调用

### 上游 MCP 工具

在 `server.upstream` 下配置命名目标，例如 `sonarqube`。每个目标设置自己的 `url`、`auth_header` 和 `auth_env`。`auth_header` 默认是 `Authorization`，环境变量应包含完整的头值，例如 `Bearer <token>`。也可用 `auth_value` 提供头值。 [共享 YAML 示例](config/relay.example.yaml)

每条 `tools/call` 按 `params._meta.upstream` 精确匹配目标名称。`default` 仅在请求显式指定时使用。缺失或空值返回 `-32602 / missing params._meta.upstream`，未知名称返回 `-32602 / unknown upstream`。本地命令和其他 method 沿用原有路由。

proxy 将请求写入 `app.log` 并按 ID 返回 `app.out` 中的响应。`server.upstream.strip_meta` 默认为 `true`，server 路由后仅移除 `params._meta.upstream`。设为 `false` 时转发完整请求体。单个命名目标可以覆盖共享值。

server 为各项目的每个上游单独维护 MCP 会话，完成 `initialize` 和 `notifications/initialized` 后发送工具请求。它接收 JSON 和 SSE 响应，保留 `result` 或 `error` 及调用方原始 ID。共享 `server.upstream.timeout` 默认为 `30s`。 [MCP 生命周期](https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle) · [MCP Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)

```json
{"jsonrpc":"2.0","id":"tool-001","method":"tools/call","params":{"_meta":{"upstream":"sonarqube"},"name":"example","arguments":{"name":"relay"}}}
```

### 宿主机命令

`server.command.allowlist` 按请求中的 `shell` 分组，每组是程序名或可执行文件绝对路径的列表。server 可以从 Git Bash、PowerShell 或 Windows 命令提示符启动，处理请求时按 `shell` 字段选择执行方式。每条命令在对应宿主机项目目录执行。显式名单会替换默认名单，`allowlist: {}` 可禁用命令调用。

- `bash` 按宿主机 `PATH` 查找白名单中的程序并直接传入参数。Unix 脚本使用自身的 shebang，Windows 上直接调用 `.exe`。
- `powershell` 支持直接执行程序，也支持按位置传参调用白名单中的 cmdlet。Windows 优先使用系统 Windows PowerShell，其次查找 `pwsh`。Unix 在 `PATH` 中查找 `pwsh`。
- `windos` 对应 Windows 命令提示符，`cmd` 也可作为请求值。该模式支持直接执行 `.exe` 和调用 `dir`、`echo` 或 `ver`，内建命令的参数会拒绝 shell 元字符。

默认 `bash` 名单包含 `find` 和 `gcloud`，前者限定为文件查找，后者限定为版本、信息和资源查询。MCP 发起端负责 `kubectl` 的只读子命令白名单。 [默认命令名单](config/relay.example.yaml)

以下示例适用于 Linux 和 macOS，在 Windows 上可将 `shell` 改为 `powershell`。

```json
{"jsonrpc":"2.0","id":"req-001","method":"vtools/cmd/exec","params":{"shell":"bash","command":"echo","args":["{\"timestamp\":\"2026-01-01T00:00:00Z\",\"message\":\"hello\"}"],"output":{"mode":"file","path":"artifacts/req-001.jsonl"}}}
```

- server 将 stdout 和 stderr 合并为同一个文件，原件直接写到 `queue.inbox_root_on_host`。文件名以请求 ID 开头，后接宿主机本地时间，精确到毫秒并带时区偏移，例如 `req-001_20260102T030405006+08:00.log`。Windows 用 `+0800` 这类文件名可用的格式。
- server 将同名副本发布到对应项目的 `.cache/artifacts/`。proxy 在同一条响应里返回 `artifact.host_path` 和 `artifact.vm_path`，MCPFather 可以使用 `vm_path` 读取或复制文件。可通过 `output.path` 的扩展名选择文件格式，省略时为 `.log`。
- 默认 `inline` 返回 `exit_code`、`stdout`、`stderr` 和 `artifact`。`file` 返回 `exit_code`、`stderr` 和 `artifact`。响应内嵌的输出流各保留前 1 MiB。
- 产物元数据还包含 `line_count`、`size_bytes`、`truncated` 和 `next_cursor`。合并内容是 JSON Lines 且含有字符串或数值类型的 `timestamp`、`ts` 或 `time` 字段时，另返回 `first_timestamp` 和 `last_timestamp`。
- `server.command.file_max_bytes` 默认 128 MiB，可用 `output.max_bytes` 为单次调用设更低上限。产物超过上限时保留字节前缀，`truncated` 为 `true`，`next_cursor` 为已写入的字节数。截断的最后一条未完整记录不计入行数或时间戳。完整文件的 `next_cursor` 为 `null`。
- 正常退出会返回实际退出码，包括非零退出。启动失败、超时和权限拒绝返回 `-32000`，`error.data` 包含 `exit_code`、`stdout`、`stderr` 和 `reason`。已启动命令的部分输出会在可发布时通过 `error.data.artifact` 返回。默认命令超时为 `30s`，到时会终止 Unix 进程组或 Windows Job Object。

宿主机 server 通过进程 stderr 输出 JSON 命令日志，可按 `project` 和 `request_id` 查找命令名、耗时、退出码、失败原因、输出字节数和产物信息。命令的 stderr 内容由对应的 JSON-RPC 响应返回。

## CI 和发布

- 发往 `main` 的 PR 会运行 Go 测试、竞态检测、构建及 Helm 校验。同仓库 PR 还会构建并实测 `linux/amd64` 和 `linux/arm64` 的 proxy、server 镜像，再把带 `dirty-pr…` 标签的镜像和预发布 Helm chart 推到 GHCR。Fork PR 运行只读构建和测试。
- 同仓库 PR 合并后，Release workflow 核对合并树与成功 CI 里测试的 PR 代码一致。它使用该 CI 记录的镜像 digest 和 chart 校验和，将同批产物晋升为正式版本。镜像复用各架构的 manifest，chart 使用同一份模板重新打包并更新 `version` 和 `appVersion`。
- 版本规则与 AuthGuard 一致。`refactor:` 提升 major，`feat:` 提升 minor，其余标题提升 patch。正式镜像在 GHCR 使用版本标签和 `latest`。正式 chart 同时发布到 GHCR OCI 和对应 GitHub Release 的 `.tgz` 附件。Dirty 产物保留用于定位 CI 记录。

两个镜像的仓库名取当前 GitHub 仓库名并追加 `-proxy`、`-server`。Chart 的 OCI 名称是 `ghcr.io/<owner>/mcp-relay-charts`。Chart 将两个 Linux 容器放在一个 Pod 中并共享队列目录。要跨 Pod 重建保留队列和产物，可以设置 `existingClaim`。Windows 宿主机命令继续由原生 server 执行。 [PR workflow](.github/workflows/ci.yml) · [Release workflow](.github/workflows/release.yml) · [Helm values](deploy/helm/mcp-relay/values.yaml)

## 验证

在根目录运行以下命令，覆盖共享库和两个子模块。

```sh
go test ./... ./mcp-relay-proxy/... ./mcp-relay-server/...
go vet ./... ./mcp-relay-proxy/... ./mcp-relay-server/...
go build ./mcp-relay-proxy/... ./mcp-relay-server/...
```
