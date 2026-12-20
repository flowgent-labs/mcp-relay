ARG GO_BUILDER_IMAGE=golang:1.26-alpine
ARG RUNTIME_IMAGE=alpine:3.24

FROM --platform=$BUILDPLATFORM ${GO_BUILDER_IMAGE} AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.work ./
COPY queue/ queue/
COPY relay/ relay/
COPY mcp-relay-proxy/ mcp-relay-proxy/
COPY mcp-relay-server/ mcp-relay-server/
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -o /out/ ./mcp-relay-proxy ./mcp-relay-server

FROM ${RUNTIME_IMAGE} AS runtime
RUN apk add --no-cache ca-certificates git \
    && addgroup -g 10001 relay \
    && adduser -D -u 10001 -G relay relay
ENV HOME=/home/relay
WORKDIR /workspace

FROM runtime AS proxy
COPY --from=build /out/mcp-relay-proxy /usr/local/bin/
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/mcp-relay-proxy"]

FROM runtime AS server
RUN apk add --no-cache bash findutils grep
COPY --from=build /out/mcp-relay-server /usr/local/bin/
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/mcp-relay-server"]
