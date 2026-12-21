#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 ]]; then
  printf 'Usage: bash %s QUEUE_FILE [app.log|app.out]\n' "$0" >&2
  exit 2
fi

queue_file=$1
direction=${2:-${queue_file##*/}}
case "$direction" in
  app.log|app.out) ;;
  *) printf 'Queue type must be app.log or app.out.\n' >&2; exit 2 ;;
esac

relay_inspect_key=${MCP_RELAY_QUEUE_KEY:-}
export -n relay_inspect_key
unset MCP_RELAY_QUEUE_KEY

if ! flags=$(pkg-config --cflags --libs libcrypto); then
  printf 'The OpenSSL development library and pkg-config are required.\n' >&2
  exit 1
fi
read -r -a crypto_flags <<< "$flags"
build_dir=$(mktemp -d)
trap 'if [[ -f "$build_dir/dump" ]]; then unlink "$build_dir/dump"; fi; rmdir "$build_dir"' EXIT
cc -std=c11 -O2 -Wall -Wextra -o "$build_dir/dump" \
  "$(dirname "$0")/openssl-dump.c" "${crypto_flags[@]}"

if [[ -z "$relay_inspect_key" ]]; then
  printf 'Queue key K: ' >&2
  IFS= read -r -s relay_inspect_key </dev/tty
  printf '\n' >&2
fi
if [[ -z "$relay_inspect_key" ]]; then
  printf 'Queue key is empty.\n' >&2
  exit 1
fi
printf '%s' "$relay_inspect_key" | "$build_dir/dump" "$queue_file" "$direction"
