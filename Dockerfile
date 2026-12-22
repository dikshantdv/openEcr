# Web UI
FROM --platform=$BUILDPLATFORM node:22-alpine AS ui
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build   # writes /internal/webui/dist

# Go binary (UI embedded)
# Runs on the build machine and cross-compiles, so ARM images need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /internal/webui/dist ./internal/webui/dist
ARG VERSION=dev TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/openecr ./cmd/openecr \
 && mkdir -p /out/data

# Scan worker: our binary next to Trivy.  docker build --target scanner
FROM aquasec/trivy:0.77.0 AS scanner
COPY --from=build /out/openecr /usr/local/bin/openecr
COPY LICENSE NOTICE THIRD_PARTY_NOTICES /usr/share/doc/openecr/
ENV GW_TRIVY_CACHE_DIR=/cache
ENTRYPOINT ["/usr/local/bin/openecr"]
CMD ["scanner"]

# Gateway (default target)
FROM gcr.io/distroless/static-debian12:nonroot AS gateway
COPY --from=build /out/openecr /openecr
COPY LICENSE NOTICE THIRD_PARTY_NOTICES /usr/share/doc/openecr/
# Owned by the nonroot user so a fresh named volume mounted here is writable.
COPY --from=build --chown=65532:65532 /out/data /data
USER nonroot
EXPOSE 8080 8081
ENTRYPOINT ["/openecr"]
CMD ["serve"]
