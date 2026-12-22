# MCP Relay Architecture Whitepaper

| Metadata | Value |
| --- | --- |
| Scope | VM transport, host execution, upstream routing, and artifact delivery |
| Companion | [简体中文](MCP-Relay-Whitepaper_ZH.md) |

## Abstract and Motivation

MCP Relay lets a VM-based MCP server use approved host tools and named MCP upstreams across a project directory mount. A proxy handles HTTP and a host server handles execution. A single host server can discover multiple projects and process each project's queue independently.

## Specification

### 1. Topology and roles

![MCP Relay architecture](assets/mcp-relay-architecture.svg)

| Role | Responsibility |
| --- | --- |
| MCPFather | Receives tool calls from clients such as OpenCode and forwards virtual-tool requests to the proxy. It can copy a returned artifact into its working directory. |
| `mcp-relay-proxy` | Receives JSON-RPC 2.0 over HTTP, appends requests to the queue, and returns responses matched by ID. |
| `mcp-relay-server` | Discovers the configured mailbox and corresponding mailboxes in direct child projects, runs one worker per active queue, and publishes responses and artifacts. |

A host project or shared parent directory is mounted at `/workspace` in its VM. The proxy writes `.cache/app.log` in that directory. The server reads the corresponding host queue and writes `app.out` next to it. Both processes read the same `relay.yaml`. [Default configuration](../../config/relay.default.yaml)

### 2. File transport

| File under `.cache/` | Purpose |
| --- | --- |
| `app.log` | Append-only request records written by the proxy |
| `app.out` | Append-only response records written by the server |
| `app.idx` | Server request byte offset |
| `app.out.idx` | Proxy response byte offset |

The two directions advance independently. Workers handle each project in queue order and commit its request offset after writing the response. Readers wait for a newline before advancing. A crash before commit can replay a command with side effects. A proxy wait timeout returns HTTP 504 and JSON-RPC error `-32000`.

### 3. MCPFather command request

MCPFather declares the virtual tool as `kind: command`. It forwards a JSON-RPC 2.0 POST to the relay HTTP endpoint. This example uses the default `bash` allowlist.

```json
{
  "jsonrpc": "2.0", "id": "cmd-001", "method": "vtools/cmd/exec",
  "params": {
    "shell": "bash", "command": "echo", "args": ["relay ready"],
    "output": {"mode": "file", "path": "report.txt"}
  }
}
```

The runner resolves an allowlisted command and passes arguments separately in the host project directory. It captures command output in the mailbox's `artifacts/` directory and names the file with the request ID and local timestamp. The host and VM paths identify the same file. Windows uses filename-safe offsets such as `+0800`. The extension comes from `output.path` and defaults to `.log`.

```json
{
  "jsonrpc": "2.0", "id": "cmd-001",
  "result": {"exit_code": 0, "stderr": "", "artifact": {
    "host_path": "/srv/projects/.cache/artifacts/cmd-001_20261220T142300041+00:00.txt",
    "vm_path": "/workspace/.cache/artifacts/cmd-001_20261220T142300041+00:00.txt",
    "line_count": 1, "size_bytes": 12, "truncated": false, "next_cursor": null
  }}
}
```

The proxy returns this response by ID. MCPFather can consume `result.artifact.vm_path` from its VM. Inline mode also returns bounded stdout and stderr. Execution failures use `error.data` and include an artifact when partial output can be published.

### 4. Upstream MCP calls

`tools/call` selects a configured endpoint by an exact `params._meta.upstream` match. A missing or unknown name returns `-32602`. The server keeps a separate MCP session per project and endpoint. `strip_meta` defaults to `true` and removes the routing field before forwarding. [MCP transports](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)

## Security Considerations

Restrict access to the shared directory and keep the proxy on a trusted listener. The host account executes allowlisted programs with its own permissions. The default key lives in `.git/objects/k/relay.queue-key` inside the shared mailbox. Use an explicit shared key kept separately when isolating key access from queue access. Artifact files follow filesystem access controls.

## Reference Implementation and Verification

The main entry points are [proxy](../../pkg/proxy/main.go), [server](../../pkg/server/main.go), and [queue](../../pkg/queue/queue.go). The [test commands](../../README.md#build-and-test) cover queue recovery, concurrent dispatch, upstream routing, and command artifact handling.
