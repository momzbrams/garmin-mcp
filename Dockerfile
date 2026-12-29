FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/garmin-mcp ./cmd/garmin-mcp \
    && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/tunnel-healthcheck ./cmd/tunnel-healthcheck

# Unmodified official runtime release; checksums from the GitHub release assets.
FROM alpine:3.22 AS tunnel
RUN apk add --no-cache ca-certificates curl unzip
ARG TARGETARCH
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) checksum=0283587a666e73943e6c1ecfc650e8b63eafa57aa1bd5a87aa6623d531bc8cbd ;; \
      arm64) checksum=ce2dd7b6b1a33ec09fdd6ea44879ed86ed1ff7170dc24f3b3ac7f31134e84fff ;; \
      *) echo 'Unsupported architecture' >&2; exit 1 ;; \
    esac; \
    curl --fail --location --proto '=https' --tlsv1.2 \
      "https://github.com/openai/tunnel-client/releases/download/v0.0.23/tunnel-client-runtime-v0.0.23-linux-${TARGETARCH}.zip" \
      -o /tmp/tunnel.zip; \
    echo "$checksum  /tmp/tunnel.zip" | sha256sum -c -; \
    mkdir /release; unzip -q /tmp/tunnel.zip -d /release; \
    chmod 0555 /release/tunnel-client-runtime; \
    mkdir -p /data/cache; chown -R 65532:65532 /data; chmod 0700 /data /data/cache

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/garmin-mcp /usr/local/bin/garmin-mcp
COPY --from=build /out/tunnel-healthcheck /usr/local/bin/tunnel-healthcheck
COPY --from=tunnel /release/tunnel-client-runtime /usr/local/bin/tunnel-client-runtime
COPY --from=tunnel /release/LICENSE /release/NOTICE /usr/share/licenses/tunnel-client/
COPY --from=tunnel --chown=65532:65532 /data /data
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/tunnel-client-runtime", "run"]
