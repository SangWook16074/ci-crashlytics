VERSION ?= $(shell cat VERSION)
LDFLAGS := -s -w -X github.com/SangWook16074/ci-crashlytics/internal/collector.Version=$(VERSION)

.PHONY: build test vet scenarios bench
build:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)" -o bin/ci-crashlytics-linux-amd64 ./cmd/ci-crashlytics
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)" -o bin/ci-crashlytics-linux-arm64 ./cmd/ci-crashlytics
test:
	go test ./...
vet:
	go vet ./...
scenarios: build
	test/docker/run-scenarios.sh
bench: build
	test/docker/bench.sh
