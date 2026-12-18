# GeoPulse region agent: Go binary + the Node render worker on the official
# Playwright image (Chromium is preinstalled; nothing is downloaded at runtime).
# The image version must match playwright-core in workers/render/package.json.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The version comes from the VERSION file (embedded); .git isn't in the build
# context, so the commit is passed in: --build-arg COMMIT=$(git rev-parse --short HEAD)
ARG COMMIT=
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X geopulse.Commit=${COMMIT} -X geopulse.Built=$(date -u +%Y-%m-%dT%H:%M:%SZ)" -o /out/geopulse-agent ./cmd/agent

FROM mcr.microsoft.com/playwright:v1.65.2-noble
WORKDIR /app
COPY workers/render/package.json workers/render/package-lock.json workers/render/
RUN cd workers/render && npm ci --omit=dev --no-audit --no-fund && npm cache clean --force
COPY workers/render/render.js workers/render/
COPY --from=build /out/geopulse-agent /usr/local/bin/geopulse-agent
# Headless only in containers: there is no display to show a window on.
ENV GEOPULSE_AGENT_ADDR=:8081 \
    GEOPULSE_RENDER_CMD="node /app/workers/render/render.js" \
    GEOPULSE_AGENT_ALLOW_HEADED=0 \
    NODE_ENV=production
EXPOSE 8081
USER pwuser
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/usr/local/bin/geopulse-agent", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/geopulse-agent"]
