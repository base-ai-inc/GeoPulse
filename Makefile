# GeoPulse tasks. On Windows without make, use scripts/dev.ps1 (same targets).
# The version is in the VERSION file (embedded by Go, see version.go). The git
# commit is passed at link time because `go run` and Docker builds can't read it.
VERSION := $(shell cat VERSION)
COMMIT  := $(shell git rev-parse --short=7 HEAD 2>/dev/null)
MODIFIED := $(if $(shell git status --porcelain --untracked-files=no 2>/dev/null),true,)
BUILT   := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X geopulse.Built=$(BUILT) -X geopulse.Commit=$(COMMIT) $(if $(MODIFIED),-X geopulse.Modified=true,)
export GEOPULSE_VERSION := $(VERSION)
export GEOPULSE_COMMIT := $(COMMIT)
CHECKER := workers/api-checker
RENDER  := workers/render

.PHONY: dev down run checker agent test test-go test-py test-node build version genkey tidy fmt vet

dev:            ## Run the full local stack in Docker (server + api-checker + agent)
	docker compose up --build

down:
	docker compose down

run:            ## Run the server directly with Go (uses .env)
	go run -ldflags "$(LDFLAGS)" ./cmd/server

checker:        ## Run the api-checker locally on 127.0.0.1:8090
	cd $(CHECKER) && uvicorn app.main:app --host 127.0.0.1 --port 8090 --no-access-log

agent:          ## Run a region agent on 127.0.0.1:8081 (drives installed Chrome; set GEOPULSE_RENDER_CHANNEL=msedge for Edge)
	cd $(RENDER) && npm ci --no-audit --no-fund
	GEOPULSE_AGENT_ADDR=127.0.0.1:8081 GEOPULSE_AGENT_REGION=auto GEOPULSE_RENDER_CHANNEL=$${GEOPULSE_RENDER_CHANNEL:-chrome} go run -ldflags "$(LDFLAGS)" ./cmd/agent

test: test-go test-py test-node

test-go:
	go test ./...

test-py:
	cd $(CHECKER) && python -m pytest -q

test-node:
	cd $(RENDER) && node --test

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w $(LDFLAGS)" -o bin/geopulse-server ./cmd/server
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w $(LDFLAGS)" -o bin/geopulse-agent ./cmd/agent

version:        ## Print the version and commit
	@go run -ldflags "$(LDFLAGS)" ./cmd/server version

genkey:
	go run ./cmd/server genkey

tidy:
	go mod tidy

fmt:
	gofmt -w cmd internal web

vet:
	go vet ./...
