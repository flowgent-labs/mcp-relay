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

Command arguments are literal argv strings. Relay checks them again before execution: no control characters, up to 4,096 bytes per arg and 16,384 bytes total, and no leading `-` on values. Flags must be in the executable's built-in flag list or a replacement list under `server.command.allowed_flags.<executable>`. This does not override existing command or operation restrictions. Windows CMD built-ins that require shell evaluation are not supported; allowlist standalone executables instead.

For the Cloud Logging virtual tools, explicitly set `server.command.allow_gcloud_logging_read: true` on the Relay execution host. It permits only `gcloud logging read` in addition to the existing read-only operations. Scope the host's GCP credentials and keep the Relay listener restricted to trusted clients.

Export `MCP_RELAY_COMMAND_ENV_<NAME>` in the server's startup environment to allow injection through `params.env.NAME`. Relay expands `$NAME` and `${NAME}` in those environment values and checks each result against the configured export; argv itself is never expanded. `HOME` comes from the execution account. Command result logs include injected keys and values, so export only values that can be logged.

```sh
export MCP_RELAY_COMMAND_ENV_KUBECONFIG="$HOME/.kube/config.gke.myproject_automation"
export MCP_RELAY_COMMAND_ENV_KUBE_LOG_LEVEL=1
```

When the request omits `params.env.KUBECONFIG`, `kubectl` uses `KUBECONFIG` from the server's startup environment. [Configuration example](config/relay.example.yaml)

### Inspect an encrypted queue

New encrypted records use AES-256-CBC and HMAC-SHA-512 authentication. Upgrade both Relay binaries together. The updated Relay can read existing AES-GCM records alongside new records in the same queue.

Run this standalone script from the project root with Git Bash on Windows or Bash on Linux and OpenSSL 3. It authenticates and decrypts current queue records to stdout and leaves the queue and offset files intact.

```sh
bash queue/debug/openssl-dump.sh .cache/app.log
```

The script resolves the key from its second argument, `MCP_RELAY_QUEUE_KEY`, or the current project's local Git origin URL, in that order. Use `app.out` for responses. For a renamed file, pass its original type (`app.log` or `app.out`) after the key. The script reports and skips legacy AES-GCM records.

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
