# Some pull_request runs omit the association. The downloaded source.json
# must still match the PR number before promotion.
[
  .workflow_runs[]
  | select(.event == "pull_request" and .head_repository.full_name == $repo
      and .head_sha == $sha and .head_branch == $branch)
  | select((((.pull_requests // []) | length) == 0)
      or any(.pull_requests[]?; .number == $pr))
]
| max_by(.run_number)
| select(.status == "completed" and .conclusion == "success")
| {id, run_attempt}
