# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
WORKDIR /src

ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH=amd64

COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/gorus ./cmd/gorus

FROM alpine:3.21

RUN apk add --no-cache ca-certificates \
    && adduser -D -u 10001 gorus \
    && mkdir -p /data \
    && chown gorus:gorus /data

COPY --from=builder /out/gorus /usr/local/bin/gorus

LABEL org.opencontainers.image.title="gorus" \
      org.opencontainers.image.description="Fast local long-term memory for AI agents: BM25, vector search and entity graph in one Go binary." \
      org.opencontainers.image.url="https://chadixearth.github.io/gorus/" \
      org.opencontainers.image.source="https://github.com/chadixearth/gorus" \
      org.opencontainers.image.licenses="MIT" \
      io.modelcontextprotocol.server.name="io.github.chadixearth/gorus"

ENV GORUS_HOME=/data
VOLUME ["/data"]
USER gorus
WORKDIR /data

ENTRYPOINT ["/usr/local/bin/gorus"]
CMD ["mcp"]
