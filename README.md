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
- Each host project mounted as `/workspace` in its VM. Git is used when deriving a queue key from the project's origin.

### Configure and run

Copy the [shared configuration example](config/relay.example.yaml) to `relay.yaml`. Set `queue.inbox_root_on_host` to the parent of your project directories. Both processes use the same configuration and each project's `.cache/` queue.

Run on the host from the source checkout.

```sh
go run ./mcp-relay-server -config relay.yaml
```

Run in the VM from its source checkout.

```sh
go run ./mcp-relay-proxy -config relay.yaml
```

Point MCPFather at `http://127.0.0.1:8080/` inside the VM. The whitepaper includes a [command request and artifact response](docs/architecture/MCP-Relay-Whitepaper.md#3-mcpfather-command-request).

### Command environment

Export `MCP_RELAY_COMMAND_ENV_<NAME>` in the server's startup environment to make `$NAME` and `${NAME}` available in command arguments and allow injection through `params.env.NAME`. The server expands the requested value and checks it against the exported value. Each expanded argument stays one argv entry, `$$` is a literal dollar sign, and `HOME` comes from the execution account. Command result logs include injected keys and values, so export only values that can be logged.

```sh
export MCP_RELAY_COMMAND_ENV_KUBECONFIG="$HOME/.kube/config.gke.myproject_automation"
export MCP_RELAY_COMMAND_ENV_KUBE_LOG_LEVEL=1
```

When the request omits `params.env.KUBECONFIG`, `kubectl` uses `KUBECONFIG` from the server's startup environment. [Configuration example](config/relay.example.yaml)

### Inspect an encrypted queue

New encrypted records use AES-256-CBC and HMAC-SHA-512 authentication. Upgrade both Relay binaries together. The updated Relay can read existing AES-GCM records alongside new records in the same queue.

Run the helper with Bash and the standard OpenSSL 3 CLI on Linux. It accepts the effective `MCP_RELAY_QUEUE_KEY` or prompts for the queue key with echo disabled. It verifies each new record before decrypting it and reads the file without updating its offsets. It reports and skips legacy AES-GCM records.

```sh
bash queue/debug/openssl-dump.sh /path/to/project/.cache/app.log \
  | jq -c '{id, method, upstream: .params._meta.upstream}'
```

Use `app.out` for responses. For a renamed queue file, pass `app.log` or `app.out` as the second argument to identify its original queue type.

### Test

```sh
go test -race ./... ./mcp-relay-proxy/... ./mcp-relay-server/...
go vet ./... ./mcp-relay-proxy/... ./mcp-relay-server/...
helm lint deploy/helm/mcp-relay
```

## Deployment

| Artifact | Reference |
| --- | --- |
| Proxy image | `ghcr.io/flowgent-labs/mcp-relay-proxy:<version>` |
| Server image | `ghcr.io/flowgent-labs/mcp-relay-server:<version>` |
| Helm chart | `oci://ghcr.io/flowgent-labs/mcp-relay-charts` with `--version <version>` |

The Helm chart runs both Linux containers in one Pod with a shared volume. Configure an existing PVC to keep queue data across Pod replacements. [Helm values](deploy/helm/mcp-relay/values.yaml)

Same-repository PRs targeting `main` test and publish dirty images and a chart. A merge promotes the tested image digests and chart to a release version. [CI workflow](.github/workflows/ci.yml) · [Release workflow](.github/workflows/release.yml)
