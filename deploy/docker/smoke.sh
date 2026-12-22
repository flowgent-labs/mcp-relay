#!/usr/bin/env bash
set -euo pipefail

proxy_image="${1:?proxy image is required}"
server_image="${2:?server image is required}"
mkdir -p .cache
work=$(mktemp -d "$PWD/.cache/docker-smoke.XXXXXX")
proxy=""
server=""
cleanup() {
  local status=$?
  for container in "$proxy" "$server"; do
    [[ -n "$container" ]] || continue
    if [[ "$status" != 0 ]]; then docker logs "$container" >&2 || true; fi
    docker rm -f "$container" >/dev/null 2>&1 || true
  done
  rm -rf "$work"
}
trap cleanup EXIT

mkdir -p "$work/projects/test-project"
printf 'relay smoke test\n' >"$work/projects/test-project/input.txt"
cat >"$work/relay.yaml" <<'YAML'
queue:
  mbox_host_path: /projects/test-project/.cache
  poll_interval: 25ms
proxy:
  listen: '0.0.0.0:8080'
  timeout: 10s
server:
  command:
    permissions:
      allow:
        - "Bash(cat *)"
YAML

common=(--pull never --user "$(id -u):$(id -g)" -v "$work/relay.yaml:/relay.yaml:ro")
if [[ -n "${MCP_RELAY_TEST_PLATFORM:-}" ]]; then
  common+=(--platform "$MCP_RELAY_TEST_PLATFORM")
fi
server=$(docker run -d "${common[@]}" -v "$work/projects:/projects" "$server_image" -config /relay.yaml)
proxy=$(docker run -d "${common[@]}" -p 127.0.0.1::8080 -v "$work/projects/test-project:/workspace" "$proxy_image" -config /relay.yaml)
port=$(docker inspect --format '{{ (index (index .NetworkSettings.Ports "8080/tcp") 0).HostPort }}' "$proxy")
url="http://127.0.0.1:$port/"

for ((attempt = 0; attempt < 100; attempt++)); do
  if curl -s --max-time 1 -o /dev/null "$url"; then break; fi
  sleep 0.1
done

payload='{"jsonrpc":"2.0","id":"smoke","method":"vtools/cmd/exec","params":{"shell":"bash","command":"cat","args":["input.txt"]}}'
response=$(curl --fail-with-body --silent --show-error --max-time 12 -H 'Content-Type: application/json' -d "$payload" "$url")
jq -e '.id == "smoke" and .result.exit_code == 0 and .result.stdout == "relay smoke test\n"
  and (.result.artifact.host_path | startswith("/projects/test-project/.cache/artifacts/"))
  and (.result.artifact.vm_path | startswith("/workspace/.cache/artifacts/"))' <<<"$response" >/dev/null
test -s "$work/projects/test-project/.cache/.git/objects/k/relay.queue-key"
printf 'Relay smoke test passed for %s.\n' "${MCP_RELAY_TEST_PLATFORM:-the local platform}"
