#!/usr/bin/env bash
set -euo pipefail

manifest=tested/source.json
registry="ghcr.io/${GITHUB_REPOSITORY_OWNER,,}"
image_prefix="ghcr.io/${GITHUB_REPOSITORY,,}"
chart_name=mcp-relay-charts
dirty_tag="dirty-pr${PR}-${SOURCE_SHA:0:12}-r${CI_RUN_ID}-a${CI_ATTEMPT}"
base_version=$(awk '/^version:/ {print $2; exit}' deploy/helm/mcp-relay/Chart.yaml)
dirty_version="${base_version}-dirty.pr${PR}.g${SOURCE_SHA:0:12}.r${CI_RUN_ID}.a${CI_ATTEMPT}"
asset="${chart_name}-${VERSION}.tgz"

test "$(git rev-parse HEAD)" = "$RELEASE_SHA"
[[ "$SOURCE_SHA" == "$HEAD_SHA" || "$SOURCE_SHA" == "$RELEASE_SHA" ]]
jq -e --arg head "$HEAD_SHA" --arg source "$SOURCE_SHA" --argjson pr "$PR" --argjson run "$CI_RUN_ID" \
  --argjson attempt "$CI_ATTEMPT" --arg tag "$dirty_tag" --arg chart "$dirty_version" '
    .head_sha == $head and (.source_sha // .head_sha) == $source and
    .pr == $pr and .run_id == $run and .run_attempt == $attempt and
    .dirty_tag == $tag and .chart_version == $chart and
    (.chart_sha256 | test("^[0-9a-f]{64}$")) and
    ([.images.bridge, .images.server] | all(test("^sha256:[0-9a-f]{64}$")))
  ' "$manifest" >/dev/null
dirty_chart="$chart_name-$dirty_version.tgz"
chart_sha=$(sha256sum "tested/$dirty_chart" | awk '{print $1}')
if [[ "$chart_sha" != "$(jq -r '.chart_sha256' "$manifest")" ]]; then
  echo "The tested Helm chart failed checksum verification." >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/staged" "$work/source" "$work/verify" dist
printf '%s' "$GH_TOKEN" | helm registry login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
helm pull "oci://$registry/$chart_name" --version "$dirty_version" --destination "$work/staged"
cmp "tested/$dirty_chart" "$work/staged/$dirty_chart"
tar -xzf "$work/staged/$dirty_chart" -C "$work/source"
helm package "$work/source/$chart_name" --destination "$work" --version "$VERSION" --app-version "$VERSION"
helm lint "$work/$asset"
helm template mcp-relay "$work/$asset" >"$work/rendered.yaml"

for role in bridge server; do
  repo="${image_prefix}-${role}"
  digest=$(jq -r --arg role "$role" '.images[$role]' "$manifest")
  source_ref="$repo@$digest"
  grep -F "image: \"$repo:$VERSION\"" "$work/rendered.yaml" >/dev/null
  docker buildx imagetools inspect "$source_ref" --raw >"$work/source-index.json"
  docker buildx imagetools inspect "$repo:$dirty_tag" --raw >"$work/dirty-index.json"
  cmp "$work/source-index.json" "$work/dirty-index.json"
  if ! docker buildx imagetools inspect "$repo:$VERSION" --raw >"$work/release-index.json"; then
    docker buildx imagetools create \
      --annotation "index:org.opencontainers.image.version=$VERSION" \
      --annotation "index:org.opencontainers.image.revision=$RELEASE_SHA" \
      --tag "$repo:$VERSION" "$source_ref"
    docker buildx imagetools inspect "$repo:$VERSION" --raw >"$work/release-index.json"
  fi
  jq -e --arg revision "$RELEASE_SHA" --arg version "$VERSION" '
    .annotations["org.opencontainers.image.revision"] == $revision and
    .annotations["org.opencontainers.image.version"] == $version and
    ([.manifests[].platform | select(.os == "linux") | .architecture] | unique | sort) == ["amd64", "arm64"]
    ' "$work/release-index.json" >/dev/null
  diff <(jq -S '.manifests | sort_by(.digest)' "$work/source-index.json") \
       <(jq -S '.manifests | sort_by(.digest)' "$work/release-index.json")
done

if helm pull "oci://$registry/$chart_name" --version "$VERSION" --destination "$work/verify"; then
  mkdir -p "$work/expected" "$work/actual"
  tar -xzf "$work/$asset" -C "$work/expected"
  tar -xzf "$work/verify/$asset" -C "$work/actual"
  diff -r "$work/expected" "$work/actual"
else
  helm push "$work/$asset" "oci://$registry"
  helm pull "oci://$registry/$chart_name" --version "$VERSION" --destination "$work/verify"
  cmp "$work/$asset" "$work/verify/$asset"
fi
cp "$work/verify/$asset" "dist/$asset"

if git rev-parse --verify --quiet "refs/tags/$TAG" >/dev/null; then
  test "$(git rev-parse "${TAG}^{commit}")" = "$RELEASE_SHA"
else
  git -c user.name='github-actions[bot]' -c user.email='github-actions[bot]@users.noreply.github.com' \
    tag -a "$TAG" "$RELEASE_SHA" -m "Release $TAG"
  git push origin "refs/tags/$TAG"
fi

if gh release view "$TAG" --json assets >"$work/release.json" 2>/dev/null; then
  if jq -e --arg asset "$asset" 'any(.assets[]; .name == $asset)' "$work/release.json" >/dev/null; then
    mkdir "$work/release-asset"
    gh release download "$TAG" --pattern "$asset" --dir "$work/release-asset"
    cmp "dist/$asset" "$work/release-asset/$asset"
  else
    gh release upload "$TAG" "dist/$asset"
  fi
else
  gh release create "$TAG" "dist/$asset" --verify-tag --generate-notes
fi

latest=$(git tag --sort=-v:refname | awk '/^v[0-9]+\.[0-9]+\.[0-9]+$/ && !found++')
if [[ "$latest" == "$TAG" ]]; then
  for role in bridge server; do
    repo="${image_prefix}-${role}"
    docker buildx imagetools create --tag "$repo:latest" "$repo:$VERSION"
  done
fi
