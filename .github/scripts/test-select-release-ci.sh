#!/usr/bin/env bash
set -euo pipefail

select_run() {
  jq -ce --argjson pr 1 --arg repo "flowgent-labs/mcp-relay" --arg sha "tested-sha" \
    --arg branch "feature" -f .github/scripts/select-release-ci.jq
}

runs=$(jq -n '
  def matching:
    {id: 42, run_number: 10, run_attempt: 2, event: "pull_request",
     head_repository: {full_name: "flowgent-labs/mcp-relay"},
     head_sha: "tested-sha", head_branch: "feature",
     status: "completed", conclusion: "success", pull_requests: []};
  {workflow_runs: [
    matching,
    (matching + {id: 43, run_number: 11, head_branch: "other"}),
    (matching + {id: 44, run_number: 12, head_sha: "untested-sha"}),
    (matching + {id: 45, run_number: 13, pull_requests: [{number: 2}]}),
    (matching + {id: 46, run_number: 14, event: "push"}),
    (matching + {id: 47, run_number: 15, head_repository: {full_name: "fork/mcp-relay"}})
  ]}')

expected='{"id":42,"run_attempt":2}'
test "$(select_run <<<"$runs")" = "$expected"
test "$(jq '.workflow_runs[0].pull_requests = [{number: 1}]' <<<"$runs" | select_run)" = "$expected"
test "$(jq 'del(.workflow_runs[0].pull_requests)' <<<"$runs" | select_run)" = "$expected"

for status in failure in_progress; do
  if jq --arg status "$status" '
    .workflow_runs += [(.workflow_runs[0] | .id = 48 | .run_number = 16 |
      if $status == "failure" then .conclusion = $status else .status = $status end)]
    ' <<<"$runs" | select_run >/dev/null; then
    echo "Accepted an older successful run while the newest matching run was $status." >&2
    exit 1
  fi
done
