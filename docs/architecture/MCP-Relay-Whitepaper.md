# MCP Relay Architecture Whitepaper

| Metadata | Value |
| --- | --- |
| Scope | VM transport, host execution, upstream routing, and artifact delivery |
| Companion | [简体中文](MCP-Relay-Whitepaper_ZH.md) |

## Abstract and Motivation

MCP Relay lets a VM-based MCP server use approved host tools and named MCP upstreams across a project directory mount. The Bridge handles HTTP and a host server handles execution. A single host server can discover multiple projects and process each project's queue independently.

## Specification

### 1. Topology and roles

![MCP Relay architecture](assets/mcp-relay-architecture.svg)

| Role | Responsibility |
| --- | --- |
| MCPFather | Receives tool calls from clients such as OpenCode and forwards virtual-tool requests to the Bridge. It can copy a returned artifact into its working directory. |
| `mcp-relay-bridge` (file Bridge) | Receives JSON-RPC 2.0 over HTTP, appends requests to the queue, and returns responses matched by ID. |
| `mcp-relay-server` | Discovers the configured mailbox and corresponding mailboxes in direct child projects, runs one worker per active queue, and publishes responses and artifacts. |

A host project or shared parent directory is mounted at `/workspace` in its VM. The Bridge writes `.cache/app.log` in that directory. The server reads the corresponding host queue and writes `app.out` next to it. Both processes can load the same `relay.yaml` in file mode. [Default configuration](../../config/relay.yaml)

### 2. File transport

| File under `.cache/` | Purpose |
| --- | --- |
| `app.log` | Append-only request records written by the Bridge |
| `app.out` | Append-only response records written by the server |
| `app.idx` | Server request byte offset |
| `app.out.idx` | Bridge response byte offset |

The two directions advance independently. Workers handle each project in queue order and commit its request offset after writing the response. Readers wait for a newline before advancing. A crash before commit can replay a command with side effects. A Bridge wait timeout returns HTTP 504 and JSON-RPC error `-32000`.

### 3. MCPFather command request

MCPFather declares the virtual tool as `kind: command`. It forwards a JSON-RPC 2.0 POST to the relay HTTP endpoint. This example uses the `direct-exec` backend with `printf` explicitly allowed.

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

The runner resolves an allowlisted command and passes arguments separately in the host project directory. It captures command output in the mailbox's `artifacts/` directory and names the file with the request ID and local timestamp. The host and VM paths identify the same file. Windows uses filename-safe offsets such as `+0800`. The extension comes from `output.path` and defaults to `.log`.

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

The Bridge returns this response by ID. MCPFather can consume `result.structuredContent.artifact.vm_path` from its VM. Inline mode also returns bounded stdout and stderr. Execution failures use `error.data` and include an artifact when partial output can be published.

### Core request flow

1. OpenCode, Claude Code or Codex calls a virtual tool with `tools/call` and a name such as `direct-exec__pod_logs`.
2. MCPFather validates input and evaluates the virtual tool. A Relay-bound step uses `tools/call`, a configured backend prefix and resolved arguments.
3. With file transport, the Bridge passes the complete request and response through the shared mailbox across the sandbox boundary. With `transport.type: connect`, the host Relay accepts MCP Streamable HTTP POSTs and standard HTTP CONNECT on the same address. CONNECT tunnels TLS traffic to HTTPS authorities configured in `relayer.backends`. Relay can read JSON and request-scoped SSE from MCP backends.
4. Relay splits `params.name` at the first configured namespace separator and checks its backend map. An `upstream` backend receives the remaining name at its configured MCP endpoint. A `relay` backend receives the remaining name at the next Relay. A local `command` backend validates the executable, argv, and environment before running the command from `params.arguments`. Both transports return the response under the original JSON-RPC ID.

### Namespaces and interoperability

The default separator is `__`. Set `relayer.namespace_separator` to `"_"` for routes that use single-underscore names. Namespace identifiers cannot contain the active separator or end in an underscore. Each hop consumes one namespace. For example, `relay-west__clickhouse__run_query` becomes `clickhouse__run_query` at the next Relay and `run_query` at the upstream. The tool suffix retains its underscores. Credentials, verification settings, and network addresses belong in operator configuration. Protocol metadata such as `progressToken` and `traceparent` stays in `_meta`. The optional `strip_meta` setting removes legacy routing and infrastructure keys.

Relay Server uses named backends in both modes. OpenCode can use its MCP endpoint directly. Fold, agentgateway, and ContextForge can treat a Relay endpoint as an upstream and apply their own policy and audit controls. A file-backed Bridge can also serve as an upstream of a policy gateway. The tool name convention matches the IETF draft and the delimiter used by fold. [Proxy Modes draft §8.2](https://www.ietf.org/archive/id/draft-gaikwad-agent-proxy-modes-00.html#section-8.2) · [MCP SEP-993](https://github.com/modelcontextprotocol/modelcontextprotocol/issues/993) · [fold example](https://docs.fold.run/try-the-demo/)

## Security Considerations

Restrict access to the shared directory and keep the Bridge on a trusted listener. The host account executes allowlisted programs with its own permissions. The default key lives in `.git/objects/k/relay.queue-key` inside the shared mailbox. Use an explicit shared key kept separately when isolating key access from queue access. Artifact files follow filesystem access controls.

## Reference Implementation and Verification

The main entry points are [Bridge](../../pkg/bridge/main.go), [server](../../pkg/relay/server/main.go), and [queue](../../pkg/transport/queue.go). The [test commands](../../README.md#build-and-test) cover queue recovery, concurrent dispatch, upstream routing, and command artifact handling.
