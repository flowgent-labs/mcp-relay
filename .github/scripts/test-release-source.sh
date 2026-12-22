#!/usr/bin/env bash
set -euo pipefail

scripts=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cd "$work"

git init --quiet
git config user.name "Release fixture"
git config user.email "fixture@example.invalid"
git config commit.gpgsign false
git remote add origin .
printf 'PR changes\n' > source.txt
git add source.txt
git commit --quiet -m "PR head"
export PR=1 HEAD_REF=feature GITHUB_REPOSITORY=flowgent-labs/mcp-relay
export HEAD_SHA GITHUB_OUTPUT="$work/outputs"
HEAD_SHA=$(git rev-parse HEAD)
git update-ref refs/pull/1/head "$HEAD_SHA"

gh() {
  printf '%s\n' "$CI_RUNS"
  return "$CI_STATUS"
}
export -f gh
export CI_RUNS CI_STATUS=0
CI_RUNS=$(jq -n --arg sha "$HEAD_SHA" --arg repo "$GITHUB_REPOSITORY" --arg branch "$HEAD_REF" '
  {workflow_runs: [{id: 42, run_number: 10, run_attempt: 2, event: "pull_request",
    head_repository: {full_name: $repo}, head_sha: $sha, head_branch: $branch,
    status: "completed", conclusion: "success", pull_requests: [{number: 1}]}]}')

assert_outputs() {
  local expected=$1
  if [[ $(cat "$GITHUB_OUTPUT") != "$expected" ]]; then
    printf 'Expected release source outputs:\n%s\nActual:\n' "$expected" >&2
    cat "$GITHUB_OUTPUT" >&2
    exit 1
  fi
}

git commit --quiet --allow-empty -m "Merge with an identical tree"
export RELEASE_SHA
RELEASE_SHA=$(git rev-parse HEAD)
test "$RELEASE_SHA" != "$HEAD_SHA"
bash "$scripts/release-source.sh"
assert_outputs "$(printf 'source_sha=%s\nrun_id=42\nattempt=2' "$HEAD_SHA")"

: > "$GITHUB_OUTPUT"
CI_RUNS='{"workflow_runs":[]}' bash "$scripts/release-source.sh"
assert_outputs "source_sha=$RELEASE_SHA"

: > "$GITHUB_OUTPUT"
if CI_STATUS=1 bash "$scripts/release-source.sh" >/dev/null 2>&1; then
  echo "Release source selection accepted a failed CI API lookup." >&2
  exit 1
fi
test ! -s "$GITHUB_OUTPUT"

printf 'Changes already on main\n' >> source.txt
git commit --quiet -am "Merge with a different tree"
RELEASE_SHA=$(git rev-parse HEAD)
CI_STATUS=1 bash "$scripts/release-source.sh"
assert_outputs "source_sha=$RELEASE_SHA"

: > "$GITHUB_OUTPUT"
if HEAD_SHA="$RELEASE_SHA" bash "$scripts/release-source.sh" >"$work/expected-error" 2>&1; then
  echo "Release source selection accepted the wrong PR head." >&2
  exit 1
fi
grep -Fq "::error::Fetched head of PR #$PR does not match" "$work/expected-error"
if RELEASE_SHA="$HEAD_SHA" bash "$scripts/release-source.sh" >"$work/expected-error" 2>&1; then
  echo "Release source selection accepted the wrong merge commit." >&2
  exit 1
fi
grep -Fq "::error::Checked-out commit does not match the merge commit" "$work/expected-error"
test ! -s "$GITHUB_OUTPUT"
