#!/usr/bin/env bash
set -euo pipefail

proxy_ref="${IMAGE_PREFIX}-proxy@${PROXY_DIGEST}"
server_ref="${IMAGE_PREFIX}-server@${SERVER_DIGEST}"
registry="ghcr.io/${GITHUB_REPOSITORY_OWNER,,}"
chart="mcp-relay-charts-${CHART_VERSION}.tgz"

for platform in linux/amd64 linux/arm64; do
  docker pull --platform "$platform" "$proxy_ref"
  docker pull --platform "$platform" "$server_ref"
  MCP_RELAY_TEST_PLATFORM="$platform" bash deploy/docker/smoke.sh "$proxy_ref" "$server_ref"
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
for role in proxy server; do
  grep -F "image: \"${IMAGE_PREFIX}-${role}:${DIRTY_TAG}\"" "$work/rendered.yaml" >/dev/null
done

docker buildx imagetools create --tag "${IMAGE_PREFIX}-proxy:${DIRTY_TAG}" "$proxy_ref"
docker buildx imagetools create --tag "${IMAGE_PREFIX}-server:${DIRTY_TAG}" "$server_ref"
printf '%s' "$GH_TOKEN" | helm registry login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
helm push "dist/$chart" "oci://$registry"

chart_sha=$(sha256sum "dist/$chart" | awk '{print $1}')
jq -n --arg sha "$HEAD_SHA" --argjson pr "$PR" \
  --argjson run "$GITHUB_RUN_ID" --argjson attempt "$GITHUB_RUN_ATTEMPT" \
  --arg tag "$DIRTY_TAG" --arg version "$CHART_VERSION" --arg chart_sha "$chart_sha" \
  --arg proxy "$PROXY_DIGEST" --arg server "$SERVER_DIGEST" \
  '{head_sha:$sha, pr:$pr, run_id:$run, run_attempt:$attempt, dirty_tag:$tag,
    chart_version:$version, chart_sha256:$chart_sha, images:{proxy:$proxy, server:$server}}' >dist/source.json
