# mcp-relay

[![Build & Test](https://github.com/flowgent-labs/mcp-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/flowgent-labs/mcp-relay/actions/workflows/ci.yml)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go)](https://go.dev/)
[![Helm](https://img.shields.io/badge/deploy-Helm-0F1689?logo=helm)](https://helm.sh/)

MCP Relay bridges a VM-based MCP server to host commands and named MCP upstreams through a shared project directory. It uses the Go standard library.

## Features

- **Shared-directory transport** carries JSON-RPC over per-project queues with persistent offsets.
- **Host command execution** runs allowlisted programs and publishes merged stdout and stderr as a VM-readable artifact.
- **MCP routing** selects a named upstream by `params._meta.upstream`.
- **Multi-project support** runs one host service for multiple VM projects.

## Architecture

![MCP Relay architecture](docs/architecture/assets/mcp-relay-architecture.svg)

[Architecture whitepaper](docs/architecture/MCP-Relay-Whitepaper.md) · [中文架构白皮书](docs/architecture/MCP-Relay-Whitepaper_ZH.md)

## Quick Start

### Requirements

- Go 1.25 or later.
- A host project or shared parent directory mounted as `/workspace` in the VM.

### Configure and run

The defaults use `queue.mbox_vm_path: "/workspace/.cache"` and `queue.mbox_host_path: 'C:\workspace\my-projects\.cache'`. Both paths identify the mailbox directory itself. Mount the host workspace `C:\workspace\my-projects` at `/workspace`. The server discovers the corresponding mailboxes in that workspace and its direct children, writes each `app.out` beside its `app.log`, and stores command output once under the active mailbox's `artifacts/` directory. `artifact.host_path` and `artifact.vm_path` refer to that same file. [Shared default configuration](config/relay.default.yaml)

The host creates `.git/objects/k/relay.queue-key` inside `mbox_host_path`. On upgrade it reuses an existing key from the old workspace location. The proxy reads the key inside `mbox_vm_path`. A configured `queue.encrypt_key` takes precedence over `MCP_RELAY_QUEUE_KEY`; either skips key file creation and must match on both sides. Use an explicit shared key if the VM mounts only a child directory. When upgrading a queue that used another key or plaintext, stop both processes and archive the four queue files before starting a fresh queue.

Run on the host from the source checkout.

```sh
go run ./pkg/server -config relay.yaml
```

Run in the VM from its source checkout.

```sh
go run ./pkg/proxy -config relay.yaml
```

Point MCPFather at `http://127.0.0.1:8080/` inside the VM. The whitepaper includes a [command request and artifact response](docs/architecture/MCP-Relay-Whitepaper.md#3-mcpfather-command-request).

### Command permissions

Use `server.command.permissions` to configure Claude Code-style rules such as `Bash(go *)`, `PowerShell(Get-Content *)` and `WinDOS(kubectl *)`. Deny rules take priority, and requests that require approval are refused by the unattended server. The server passes literal argv and runs commands with the host account's permissions. Existing configs must replace `allow_commands` with `permissions.allow`. [Default configuration](config/relay.default.yaml)

The matcher supports `Read` and `WebFetch` rules for structured inputs. Relay checks explicit file operands of recognized readers against `Read` rules. Programs control their own filesystem and network access, and upstream MCP routing uses its configured endpoint.

For binary command downloads, use `output: {"mode":"file","stream":"stdout"}` in the command request. Relay keeps stderr separate and discards the artifact if the command fails or exceeds the byte limit. Successful artifact metadata includes `stream: "stdout"`; without this option, artifacts still contain both streams.

Command requests can carry `stdin_base64` as single-line standard Base64, up to 64 KiB decoded. Relay validates and decodes it directly to the process's stdin without shell expansion or adding it to argv. Command authorization and the executing account's permissions still apply.

`permissions.prefix_envs` allows request variables such as `KUBE_LOG_LEVEL` by default. A name ending in `_` or `*` matches a prefix. Other entries match a single name. Set `MCP_RELAY_COMMAND_ENV_<NAME>` on the host to pin an allowed variable to a value. Relay expands `$NAME` and `${NAME}` only in environment values using host exports and the execution account's `HOME`.

```sh
export MCP_RELAY_COMMAND_ENV_KUBECONFIG="$HOME/.kube/config.gke.myproject_automation"
```

A requested `KUBECONFIG` must match the host pin or the server's `KUBECONFIG`. When the request omits it, `kubectl` uses its inherited host configuration.

Start the Windows server from PowerShell, Command Prompt, or Git Bash. The request's `shell` selects the execution mode. For `shell: bash`, Relay runs native executables directly and discovers Git Bash from PATH or the Git for Windows installer registration when a tool uses a Bash launcher. A command installed with both a batch file and a Bash launcher uses the Bash launcher. Batch-only commands require a native executable or a Bash-compatible launcher. On Linux and macOS, the server launches native executables and executable scripts directly.

`logging.level: INFO` logs the requested command and arguments, the actual executable and its full `argv`, and the execution outcome. Set `DEBUG` to include the same invocation details with captured stdout, stderr, and the injected environment.

### Inspect an encrypted queue

New encrypted records use AES-256-CBC and HMAC-SHA-512 authentication. Upgrade both Relay binaries together. The updated Relay can read existing AES-GCM records alongside new records in the same queue.

Run this standalone script with Bash and OpenSSL 3. It authenticates and decrypts current queue records to stdout and leaves the queue and offset files intact.

```sh
bash /path/to/mcp-relay/pkg/queue/debug/queue-dump.sh /path/to/workspace/.cache/app.log
```

The script first uses its second argument or `MCP_RELAY_QUEUE_KEY`. It then searches the queue's directory and its ancestors for `.git/objects/k/relay.queue-key`, with the current workspace as a fallback for copied logs. Use `app.out` for responses. For a renamed file, pass its original type (`app.log` or `app.out`) after the key. The script reports and skips legacy AES-GCM records.

### Build and test

```sh
make build
make test-ut
make build-image && make test-it
```

`make build` writes both binaries to `bin/<os>-<arch>/`. Use `make build-all` for Linux, macOS, and Windows builds. The integration target requires Docker, Bash, curl, and jq. Use `PROXY_IMAGE` and `SERVER_IMAGE` to test images already loaded locally.

## Deployment

| Artifact | Reference |
| --- | --- |
| Proxy image | `ghcr.io/flowgent-labs/mcp-relay-proxy:<version>` |
| Server image | `ghcr.io/flowgent-labs/mcp-relay-server:<version>` |
| Helm chart | `oci://ghcr.io/flowgent-labs/mcp-relay-charts` with `--version <version>` |

The Helm chart runs both Linux containers in one Pod with a shared volume. Configure an existing PVC to keep queue data across Pod replacements. [Helm values](deploy/helm/mcp-relay/values.yaml)

Same-repository PRs targeting `main` test and publish dirty images and a chart. Release reuses those artifacts when the merged tree matches the tested PR tree. If the trees differ or matching CI is unavailable, Release builds and tests the exact merge commit and promotes the resulting image digests and chart. [CI workflow](.github/workflows/ci.yml) · [Release workflow](.github/workflows/release.yml)
