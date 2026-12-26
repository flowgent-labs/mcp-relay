#!/usr/bin/env bash
set -euo pipefail

bridge_image="${1:?bridge image is required}"
server_image="${2:?server image is required}"
mkdir -p .cache
work=$(mktemp -d "$PWD/.cache/docker-smoke.XXXXXX")
bridge=""
server=""
request_pid=""
cleanup() {
  local status=$?
  if [[ -n "$request_pid" ]]; then
    kill "$request_pid" 2>/dev/null || true
    wait "$request_pid" 2>/dev/null || true
  fi
  for container in "$bridge" "$server"; do
    [[ -n "$container" ]] || continue
    if [[ "$status" != 0 ]]; then docker logs "$container" >&2 || true; fi
    docker rm -f "$container" >/dev/null 2>&1 || true
  done
  rm -rf "$work"
}
trap cleanup EXIT

project="$work/projects/test-project"
mailbox="$project/.cache"
host_artifacts=/projects/test-project/.cache/artifacts
vm_artifacts=/workspace/.cache/artifacts
mkdir -p "$project" "$work/fixtures"
printf 'relay smoke test\n' >"$project/input.txt"
cat >"$work/fixtures/gcloud" <<'SH'
#!/bin/sh
set -eu
[ "$1" = logging ] && [ "$2" = read ] || exit 2
printf '[{"message":"staged"}'
while [ ! -f /fixtures/release-log ]; do
  sleep 0.05
done
printf ',{"message":"published"}]\n'
SH
chmod 0700 "$work/fixtures/gcloud"
cat >"$work/relay.yaml" <<'YAML'
relayer:
  transport:
    type: file
    file:
      mbox_host_path: /projects/test-project/.cache
      poll_interval: 25ms
  backends:
    direct-exec:
      kind: command
      permissions:
        allow:
          - "Bash(cat *)"
          - "Bash(gcloud *)"
bridge:
  listen: '0.0.0.0:8080'
  timeout: 20s
YAML

common=(--pull never --user "$(id -u):$(id -g)" -v "$work/relay.yaml:/relay.yaml:ro")
if [[ -n "${MCP_RELAY_TEST_PLATFORM:-}" ]]; then
  common+=(--platform "$MCP_RELAY_TEST_PLATFORM")
fi
server=$(docker run -d "${common[@]}" -v "$work/projects:/projects" -v "$work/fixtures:/fixtures:ro" \
  -e PATH=/fixtures:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin "$server_image" -config /relay.yaml)
bridge=$(docker run -d "${common[@]}" -p 127.0.0.1::8080 -v "$project:/workspace" "$bridge_image" -config /relay.yaml)
port=$(docker inspect --format '{{ (index (index .NetworkSettings.Ports "8080/tcp") 0).HostPort }}' "$bridge")
url="http://127.0.0.1:$port/"

for ((attempt = 0; attempt < 100; attempt++)); do
  if curl -s --max-time 1 -o /dev/null "$url"; then break; fi
  sleep 0.1
done

payload='{"jsonrpc":"2.0","id":"smoke","method":"tools/call","params":{"name":"command-exec__cat","arguments":{"shell":"bash","command":"cat","args":["input.txt"]}}}'
response=$(curl --fail-with-body --silent --show-error --max-time 12 -H 'Content-Type: application/json' -d "$payload" "$url")
jq -e '.id == "smoke" and .result.structuredContent.exit_code == 0 and .result.structuredContent.stdout == "relay smoke test\n"
  and (.result.structuredContent.artifact.host_path | startswith("/projects/test-project/.cache/artifacts/"))
  and (.result.structuredContent.artifact.vm_path | startswith("/workspace/.cache/artifacts/"))' <<<"$response" >/dev/null
test -s "$mailbox/.git/objects/k/relay.queue-key"

assert_no_stray_output() {
  local directory name
  for directory in "$work/projects" "$project" "$mailbox"; do
    for name in "$directory"/.relay-output-* "$directory"/{smoke,gcp-log-download}_*.log; do
      if [[ -e "$name" ]]; then
        printf 'Artifact outside the mailbox artifacts directory: %s\n' "$name" >&2
        return 1
      fi
    done
  done
}

# Exercise the same file-mode logging read request as the generated download tool.
payload='{"jsonrpc":"2.0","id":"gcp-log-download","method":"tools/call","params":{"name":"direct-exec__gcp_log_download","arguments":{"shell":"bash","command":"gcloud","args":["logging","read","--project=relay-smoke","--limit=1","--format=json","--quiet","--","timestamp >= 2026-12-22T00:00:00Z"],"output":{"mode":"file"}}}}'
curl --fail-with-body --silent --show-error --max-time 22 -H 'Content-Type: application/json' -d "$payload" "$url" >"$work/download.json" &
request_pid=$!
for ((attempt = 0; attempt < 100; attempt++)); do
  staging=("$mailbox/artifacts"/.relay-output-*)
  if [[ "${#staging[@]}" == 1 && -s "${staging[0]}" ]]; then break; fi
  sleep 0.1
done
test "${#staging[@]}" = 1
test -s "${staging[0]}"
temp_vm="$vm_artifacts/${staging[0]##*/}"
test "$(docker exec "$bridge" cat "$temp_vm")" = '[{"message":"staged"}'
assert_no_stray_output
printf 'Staging artifact: host=%s/%s vm=%s\n' "$host_artifacts" "${staging[0]##*/}" "$temp_vm"

touch "$work/fixtures/release-log"
wait "$request_pid"
request_pid=""
jq -e '.id == "gcp-log-download" and .result.structuredContent.exit_code == 0' "$work/download.json" >/dev/null
host_path=$(jq -er '.result.structuredContent.artifact.host_path' "$work/download.json")
vm_path=$(jq -er '.result.structuredContent.artifact.vm_path' "$work/download.json")
name=${host_path##*/}
[[ "$name" == gcp-log-download_*.log ]]
test "$host_path" = "$host_artifacts/$name"
test "$vm_path" = "$vm_artifacts/$name"
expected='[{"message":"staged"},{"message":"published"}]'
test "$(<"$mailbox/artifacts/$name")" = "$expected"
test "$(docker exec "$bridge" cat "$vm_path")" = "$expected"
test ! -e "${staging[0]}"
assert_no_stray_output
printf 'Published artifact: host=%s vm=%s\n' "$host_path" "$vm_path"
printf 'Relay smoke test passed for %s.\n' "${MCP_RELAY_TEST_PLATFORM:-the local platform}"
