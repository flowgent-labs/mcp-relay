#!/usr/bin/env bash
set -euo pipefail

test "$(git rev-parse HEAD)" = "$SOURCE_SHA"

bridge_ref="${IMAGE_PREFIX}-bridge@${BRIDGE_DIGEST}"
server_ref="${IMAGE_PREFIX}-server@${SERVER_DIGEST}"
registry="ghcr.io/${GITHUB_REPOSITORY_OWNER,,}"
chart="mcp-relay-charts-${CHART_VERSION}.tgz"

bridge_index=$(docker buildx imagetools inspect "$bridge_ref" --raw)
server_index=$(docker buildx imagetools inspect "$server_ref" --raw)

platform_digest() {
  jq -er --arg arch "$1" '
    [.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest]
    | if length == 1 then .[0] else error("expected one Linux manifest for " + $arch) end
  '
}

for platform in linux/amd64 linux/arm64; do
  bridge_digest=$(platform_digest "${platform#linux/}" <<<"$bridge_index")
  server_digest=$(platform_digest "${platform#linux/}" <<<"$server_index")
  bridge_platform_ref="${IMAGE_PREFIX}-bridge@$bridge_digest"
  server_platform_ref="${IMAGE_PREFIX}-server@$server_digest"
  docker pull --platform "$platform" "$bridge_platform_ref"
  docker pull --platform "$platform" "$server_platform_ref"
  MCP_RELAY_TEST_PLATFORM="$platform" make test-it BRIDGE_IMAGE="$bridge_platform_ref" SERVER_IMAGE="$server_platform_ref"
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R deploy/helm/mcp-relay "$work/chart"
sed -i.bak "s|^  repositoryPrefix: .*|  repositoryPrefix: ${IMAGE_PREFIX}|" "$work/chart/values.yaml"
rm "$work/chart/values.yaml.bak"
mkdir -p dist
helm package "$work/chart" --destination dist --version "$CHART_VERSION" --app-version "$DIRTY_TAG"
helm lint "dist/$chart"
helm template mcp-relay "dist/$chart" >"$work/rendered.yaml"
for role in bridge server; do
  grep -F "image: \"${IMAGE_PREFIX}-${role}:${DIRTY_TAG}\"" "$work/rendered.yaml" >/dev/null
done

docker buildx imagetools create --tag "${IMAGE_PREFIX}-bridge:${DIRTY_TAG}" "$bridge_ref"
docker buildx imagetools create --tag "${IMAGE_PREFIX}-server:${DIRTY_TAG}" "$server_ref"
printf '%s' "$GH_TOKEN" | helm registry login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
helm push "dist/$chart" "oci://$registry"

chart_sha=$(sha256sum "dist/$chart" | awk '{print $1}')
jq -n --arg head "$HEAD_SHA" --arg source "$SOURCE_SHA" --argjson pr "$PR" \
  --argjson run "$GITHUB_RUN_ID" --argjson attempt "$GITHUB_RUN_ATTEMPT" \
  --arg tag "$DIRTY_TAG" --arg version "$CHART_VERSION" --arg chart_sha "$chart_sha" \
  --arg bridge "$BRIDGE_DIGEST" --arg server "$SERVER_DIGEST" \
  '{head_sha:$head, source_sha:$source, pr:$pr, run_id:$run, run_attempt:$attempt, dirty_tag:$tag,
    chart_version:$version, chart_sha256:$chart_sha, images:{bridge:$bridge, server:$server}}' >dist/source.json
