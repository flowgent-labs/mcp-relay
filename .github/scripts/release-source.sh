#!/usr/bin/env bash
set -euo pipefail

if [[ "$(git rev-parse HEAD)" != "$RELEASE_SHA" ]]; then
  echo "::error::Checked-out commit does not match the merge commit $RELEASE_SHA."
  exit 1
fi
pr_head_ref="refs/relay/release/pr-$PR"
git fetch --no-tags --no-write-fetch-head origin "+refs/pull/${PR}/head:$pr_head_ref"
if [[ "$(git rev-parse "$pr_head_ref")" != "$HEAD_SHA" ]]; then
  echo "::error::Fetched head of PR #$PR does not match $HEAD_SHA."
  exit 1
fi

if [[ "$(git rev-parse 'HEAD^{tree}')" != "$(git rev-parse "$HEAD_SHA^{tree}")" ]]; then
  echo "::notice::The merge tree differs from the PR head. Building and testing $RELEASE_SHA for this release."
else
  scripts=$(dirname -- "${BASH_SOURCE[0]}")
  runs=$(gh api --method GET "repos/${GITHUB_REPOSITORY}/actions/workflows/ci.yml/runs" \
    -f event=pull_request -f head_sha="$HEAD_SHA" -f branch="$HEAD_REF" -f per_page=100)
  run=$(jq -c --argjson pr "$PR" --arg repo "$GITHUB_REPOSITORY" --arg sha "$HEAD_SHA" \
    --arg branch "$HEAD_REF" -f "$scripts/select-release-ci.jq" <<<"$runs")
  if [[ -n "$run" ]]; then
    {
      echo "source_sha=$HEAD_SHA"
      echo "run_id=$(jq -r '.id' <<<"$run")"
      echo "attempt=$(jq -r '.run_attempt' <<<"$run")"
    } >> "$GITHUB_OUTPUT"
    exit 0
  fi
  echo "::notice::No matching successful CI run for PR #$PR. Building and testing $RELEASE_SHA for this release."
fi

echo "source_sha=$RELEASE_SHA" >> "$GITHUB_OUTPUT"
