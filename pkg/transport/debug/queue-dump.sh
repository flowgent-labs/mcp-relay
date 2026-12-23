#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

if [[ $# -lt 1 || $# -gt 3 ]]; then
  printf 'Usage: bash %s QUEUE_FILE [KEY] [app.log|app.out]\n' "$0" >&2
  exit 2
fi

file=$1
case "$OSTYPE" in
  msys*|cygwin*) file=${file//\\//} ;;
esac
direction=${3:-${file##*/}}
case "$direction" in
  app.log|app.out) ;;
  *) printf 'Queue type must be app.log or app.out.\n' >&2; exit 2 ;;
esac

find_workspace_key() {
  local dir=. candidate
  if [[ "$file" == */* ]]; then
    dir=${file%/*}
    dir=${dir:-/}
  fi
  dir=$(CDPATH= cd -P -- "$dir" && pwd -P) || return
  while :; do
    candidate="${dir%/}/.git/objects/k/relay.queue-key"
    if [[ -f "$candidate" ]]; then
      printf '%s\n' "$candidate"
      return
    fi
    [[ "$dir" == / ]] && return 1
    dir=${dir%/*}
    dir=${dir:-/}
  done
}

export -n key password parameters mac_key inner_pad outer_pad
key=${2:-${MCP_RELAY_QUEUE_KEY:-}}
unset MCP_RELAY_QUEUE_KEY
if [[ -z "$key" ]]; then
  key_file=$(find_workspace_key) || key_file=.git/objects/k/relay.queue-key
  if [[ -f "$key_file" ]]; then
    key=$(<"$key_file")
    key=${key%$'\r'}
  fi
fi
if [[ -z "$key" ]]; then
  printf 'Queue key: ' >&2
  IFS= read -rs key </dev/tty
  printf '\n' >&2
fi
if [[ -z "$key" ]]; then
  printf 'Queue key is empty.\n' >&2
  exit 2
fi

# Keep passphrases and derived authentication keys out of OpenSSL's argv.
password=$(printf '%s' "$key" | openssl base64 -A)
unset key
options=(-aes-256-cbc -pbkdf2 -iter 210000 -md sha512 -pass env:MCP_RELAY_DUMP_PASSPHRASE)
openssl_enc() {
  # Windows OpenSSL supports env: and leaves stdin available for ciphertext.
  MCP_RELAY_DUMP_PASSPHRASE="$password" openssl enc "${options[@]}" "$@"
}
parameters=$(openssl_enc -S 6d637071326d6163 -P)
mac_key=${parameters#*key=}
mac_key=${mac_key%%$'\n'*}
mac_key=${mac_key%$'\r'}
unset parameters
if [[ ! "$mac_key" =~ ^[0-9A-Fa-f]{64}$ ]]; then
  printf 'Could not read the authentication key from OpenSSL.\n' >&2
  exit 1
fi

# Standard HMAC-SHA-512 pads for the queue format in encryption_cbc.go.
inner_pad= outer_pad=
for ((i = 0; i < 128; i++)); do
  byte=0
  if ((i < 32)); then byte=$((16#${mac_key:i*2:2})); fi
  printf -v inner_pad '%s\\x%02x' "$inner_pad" "$((byte ^ 0x36))"
  printf -v outer_pad '%s\\x%02x' "$outer_pad" "$((byte ^ 0x5c))"
done
unset mac_key

decode_base64() {
  printf '%s\n' "$1" | fold -w 64 | openssl base64 -d
}

record_tag() {
  local iv=$1 data=$2 i
  {
    printf '%b' "$outer_pad"
    {
      printf '%b%s' "$inner_pad" "$direction"
      for ((i = 0; i < 32; i += 2)); do printf '%b' "\\x${iv:i:2}"; done
      decode_base64 "$data" || return
      printf '\000\000\000\000\000\000\000\070'
    } | openssl dgst -sha512 -binary
  } | openssl dgst -sha512 -r
}

prefix='"mcp-relay-aes-cbc-hs512-v2:'
legacy_prefix='"mcp-relay-aes-gcm-v1:'
pattern='^([0-9a-f]{32}):([A-Za-z0-9+/]+={0,2}):([0-9a-f]{64})"$'
line=0 legacy=0
while IFS= read -r record; do
  line=$((line + 1))
  record=${record%$'\r'}
  if [[ "$record" == "$legacy_prefix"* ]]; then
    legacy=$((legacy + 1))
    continue
  fi
  if [[ "$record" != "$prefix"* || ! ${record#"$prefix"} =~ $pattern ]]; then
    printf '%s:%d: invalid encrypted queue record\n' "$file" "$line" >&2
    exit 1
  fi
  iv=${BASH_REMATCH[1]} data=${BASH_REMATCH[2]} tag=${BASH_REMATCH[3]}
  computed=$(record_tag "$iv" "$data")
  if [[ "${computed:0:64}" != "$tag" ]]; then
    printf '%s:%d: queue authentication failed (check key and queue type)\n' "$file" "$line" >&2
    exit 1
  fi
  decode_base64 "$data" | openssl_enc -d -S 6d63707132656e63 -iv "$iv"
  printf '\n'
done <"$file"

if ((legacy > 0)); then
  printf '%s: skipped %d legacy AES-GCM record(s)\n' "$file" "$legacy" >&2
  if ((legacy == line)); then exit 1; fi
fi
