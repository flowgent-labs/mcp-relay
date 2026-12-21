#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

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

queue_key=${MCP_RELAY_QUEUE_KEY:-}
export -n queue_key
unset MCP_RELAY_QUEUE_KEY
if [[ -z "$queue_key" ]]; then
  printf 'Queue key K: ' >&2
  IFS= read -rs queue_key </dev/tty
  printf '\n' >&2
fi
if [[ -z "$queue_key" ]]; then
  printf 'Queue key is empty.\n' >&2
  exit 1
fi

# See queue/encryption_cbc.go. Read the passphrase over a pipe, away from argv.
password=$(printf '%s' "$queue_key" | openssl base64 -A)
unset queue_key
kdf_options=(-aes-256-cbc -pbkdf2 -iter 210000 -md sha512 -pass fd:3)
mac_parameters=$(openssl enc "${kdf_options[@]}" -S 6d637071326d6163 -P 3<<<"$password")
mac_key=${mac_parameters#*key=}
mac_key=${mac_key%%$'\n'*}
unset mac_parameters
if [[ ! "$mac_key" =~ ^[0-9A-Fa-f]{64}$ ]]; then
  printf 'Could not read the authentication key from OpenSSL.\n' >&2
  exit 1
fi

# OpenSSL's HMAC command takes its key in argv. Build the standard HMAC pads
# once and feed the two SHA-512 operations through stdin.
inner_pad= outer_pad=
for ((i = 0; i < 128; i++)); do
  byte=0
  if (( i < 32 )); then
    byte=$((16#${mac_key:i*2:2}))
  fi
  printf -v inner_pad '%s\\x%02x' "$inner_pad" "$((byte ^ 0x36))"
  printf -v outer_pad '%s\\x%02x' "$outer_pad" "$((byte ^ 0x5c))"
done
unset mac_key

ciphertext_bytes() {
  printf '%s' "$1" | fold -w 64 | openssl base64 -d
}

record_tag() {
  local iv=$1 ciphertext=$2 i
  {
    printf '%b' "$outer_pad"
    {
      printf '%b%s' "$inner_pad" "$direction"
      for ((i = 0; i < 32; i += 2)); do
        printf '%b' "\\x${iv:i:2}"
      done
      ciphertext_bytes "$ciphertext" || return
      # AAD is the seven-byte queue name. Encode its bit length as uint64 BE.
      printf '\000\000\000\000\000\000\000\070'
    } | openssl dgst -sha512 -binary
  } | openssl dgst -sha512 -binary | od -An -v -tx1 | tr -d ' \n'
}

prefix='"mcp-relay-aes-cbc-hs512-v2:'
legacy_prefix='"mcp-relay-aes-gcm-v1:'
record_pattern='^([0-9a-f]{32}):([A-Za-z0-9+/]+={0,2}):([0-9a-f]{64})"$'
line=0 legacy=0
while IFS= read -r record; do
  line=$((line + 1))
  if [[ "$record" == "$legacy_prefix"* ]]; then
    legacy=$((legacy + 1))
    continue
  fi
  if [[ "$record" != "$prefix"* || ! ${record#"$prefix"} =~ $record_pattern ]]; then
    printf '%s:%d: invalid encrypted queue record\n' "$queue_file" "$line" >&2
    exit 1
  fi
  iv=${BASH_REMATCH[1]} ciphertext=${BASH_REMATCH[2]} tag=${BASH_REMATCH[3]}
  computed=$(record_tag "$iv" "$ciphertext")
  if [[ "${computed:0:64}" != "$tag" ]]; then
    printf '%s:%d: queue authentication failed (check K and queue type)\n' "$queue_file" "$line" >&2
    exit 1
  fi
  ciphertext_bytes "$ciphertext" | openssl enc -d "${kdf_options[@]}" \
    -S 6d63707132656e63 -iv "$iv" 3<<<"$password"
  printf '\n'
done < "$queue_file"

if (( legacy > 0 )); then
  printf '%s: skipped %d legacy AES-GCM record(s)\n' "$queue_file" "$legacy" >&2
  if (( legacy == line )); then
    exit 1
  fi
fi
