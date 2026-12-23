# Relay Architecture

The Relay uses one namespaced JSON-RPC dispatcher for file and CONNECT modes. See the [Relay whitepaper](architecture/MCP-Relay-Whitepaper.md).

## Core request flow

An MCP client calls the broker with `tools/call`. The broker evaluates the selected virtual tool and forwards a `tools/call` whose `params.name` contains the destination namespace. In file mode, a Bridge moves the complete request and response through a shared mailbox across the sandbox boundary. In CONNECT mode, the host Relay accepts the same request at its MCP listener. Both preserve the JSON-RPC ID.

Relay Server splits `params.name` at the first configured separator. A `kind: upstream` backend receives the suffix at the configured MCP endpoint. A `kind: relay` backend receives the suffix at the next Relay. A local `kind: command` backend validates the executable, argv and environment before execution.

## Namespaces and interoperability

An endpoint receives one namespace per hop. With the default `__` separator, `west__sonar__issues` becomes `sonar__issues` at the next Relay and then `issues` at Sonar. Set `relayer.namespace_separator: "_"` to use the single-underscore convention. Backend names cannot contain the selected separator or end in an underscore. Tool suffixes may contain additional delimiters. Credentials, network addresses and verification policy are operator configuration. Protocol metadata stays in `_meta`.

File transport specializes the request/response exchange for environments that share storage across a network boundary. CONNECT mode provides a Streamable HTTP MCP endpoint and an HTTP CONNECT listener on the same address. The tunnel transfers TLS traffic to the HTTPS authorities configured in `relayer.backends`. Fold, agentgateway and ContextForge can treat a Relay endpoint as an upstream and apply their own policy and audit controls. Fold uses the same double-underscore convention. [Proxy Modes draft §8.2](https://www.ietf.org/archive/id/draft-gaikwad-agent-proxy-modes-00.html#section-8.2) · [MCP SEP-993](https://github.com/modelcontextprotocol/modelcontextprotocol/issues/993) · [fold example](https://docs.fold.run/try-the-demo/)
