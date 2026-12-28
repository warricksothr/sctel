# sctel dev tasks. `just` lists them.

set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# Every build and test is cgo-free.
export CGO_ENABLED := "0"

# Every GOOS/GOARCH pair that must build without cgo.
targets := "linux/amd64 linux/arm64 darwin/arm64 windows/amd64"

# The only modules the build may depend on, besides the standard library:
# gRPC and what it requires, and x/term for the passphrase prompt.
allowed_modules := "google.golang.org/grpc google.golang.org/protobuf google.golang.org/genproto/googleapis/rpc golang.org/x/net golang.org/x/sys golang.org/x/term golang.org/x/text"

default:
    @just --list

# Build bin/sctel.
build:
    go build -trimpath -o bin/ ./cmd/sctel

# Run the tests.
test:
    go test ./...

# go vet.
vet:
    go vet ./...

# Rewrite sources with gofmt.
fmt:
    gofmt -w .

# Fail if gofmt would change a file.
fmt-check:
    @diff=$(gofmt -l .); if [ -n "$diff" ]; then echo "gofmt issues in:"; echo "$diff"; exit 1; fi

# Fail if the build links a module outside allowed_modules.
deps-check:
    #!/usr/bin/env bash
    set -euo pipefail
    allowed=" {{allowed_modules}} "
    bad=0
    for m in $(go list -deps -f '{{"{{"}}with .Module{{"}}"}}{{"{{"}}.Path{{"}}"}}{{"{{"}}end{{"}}"}}' ./... | sort -u); do
        if [ "$m" = "github.com/warricksothr/sctel" ]; then continue; fi
        if [[ "$allowed" != *" $m "* ]]; then echo "unexpected module in the build: $m"; bad=1; fi
    done
    exit $bad

# vet, gofmt, and the dependency check.
lint: vet fmt-check deps-check

# Build every package for every target.
cross:
    for t in {{targets}}; do \
        echo "== $t"; \
        GOOS=${t%/*} GOARCH=${t#*/} go build ./...; \
    done

# Rebuild telemetryv1 from proto/.
generate:
    ./generate.sh

# Every check a source checkout can run.
ci: lint test cross
