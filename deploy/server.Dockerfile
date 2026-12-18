# GeoPulse server: static Go binary (no CGO) on a distroless non-root base.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The version comes from the VERSION file (embedded); .git isn't in the build
# context, so the commit is passed in: --build-arg COMMIT=$(git rev-parse --short HEAD)
ARG COMMIT=
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X geopulse.Commit=${COMMIT} -X geopulse.Built=$(date -u +%Y-%m-%dT%H:%M:%SZ)" -o /out/geopulse-server ./cmd/server \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/geopulse-server /usr/local/bin/geopulse-server
# Pre-create /data owned by nonroot so a fresh named volume is writable.
COPY --from=build --chown=65532:65532 /out/data /data
ENV GEOPULSE_ADDR=:8088 \
    GEOPULSE_DATA_DIR=/data \
    GEOPULSE_LOG_FORMAT=json
VOLUME ["/data"]
EXPOSE 8088
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/usr/local/bin/geopulse-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/geopulse-server"]
CMD ["serve"]
