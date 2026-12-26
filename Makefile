KEEP ?= 0
VM ?= qlab-k3s

.PHONY: test multipass multipass-keep shell build
test:
	python3 -B internal/host/node_test.py
	go test ./...
	go vet ./...

multipass:
	QLAB_KEEP="$(KEEP)" QLAB_VM="$(VM)" go test -timeout 40m -tags multipass -count=1 -v ./integration

multipass-keep: KEEP=1
multipass-keep: multipass

shell:
	multipass shell "$(VM)"

VERSION ?= 0.1.0
REVISION := $(shell git rev-parse HEAD 2>/dev/null || echo unknown)$(shell git diff --quiet HEAD 2>/dev/null || echo -dirty)
build:
	CGO_ENABLED=0 GOOS=linux go build -ldflags "-X main.version=$(VERSION) -X main.revision=$(REVISION)" -o bootstrap ./cmd/bootstrap

DOMAIN ?= qlab.test
.PHONY: access
access: build
	test -s users.yaml
	multipass transfer bootstrap "$(VM):bootstrap-access"
	multipass transfer users.yaml "$(VM):users.yaml"
	multipass exec "$(VM)" -- sudo ./bootstrap-access access "$(DOMAIN)" users.yaml

.PHONY: install multipass-install
install: build
	multipass transfer bootstrap "$(VM):bootstrap"
	multipass exec "$(VM)" -- sudo ./bootstrap install "$(DOMAIN)"

multipass-install:
	QLAB_FULL=1 QLAB_KEEP="$(KEEP)" QLAB_VM="$(VM)" go test -timeout 50m -tags multipass -count=1 -v ./integration

.PHONY: gitops
gitops: build
	multipass transfer bootstrap "$(VM):bootstrap"
	multipass exec "$(VM)" -- sudo ./bootstrap gitops

.PHONY: multipass-network
multipass-network:
	QLAB_VM="$(VM)" go test -timeout 6m -tags multipass -count=1 -v -run '^TestCiliumEgress$$' ./internal/gitops

.PHONY: multipass-budget
multipass-budget:
	QLAB_VM="$(VM)" go test -timeout 10m -tags multipass -count=1 -v -run '^TestBudgetMultipass$$' ./internal/gitops

TENANT ?= acme
RUNNER_VERSION := 12.13.3

.PHONY: multipass-actions multipass-registry
multipass-actions: build
	@set -eu; tmp=$$(mktemp -d); trap 'rm -f "$$tmp/runner"; rmdir "$$tmp"' EXIT; \
	curl --fail --silent --show-error --location --retry 2 --max-time 300 \
	  "https://code.forgejo.org/forgejo/runner/releases/download/v$(RUNNER_VERSION)/forgejo-runner-$(RUNNER_VERSION)-linux-$$(go env GOARCH)" -o "$$tmp/runner"; \
	multipass transfer "$$tmp/runner" "$(VM):qlab-runner"; \
	multipass transfer bootstrap "$(VM):bootstrap-actions"; \
	multipass exec "$(VM)" -- sudo ./bootstrap-actions actions-test "$(TENANT)" ./qlab-runner

multipass-registry:
	@set -eu; tmp=$$(mktemp -d); trap 'rm -f "$$tmp/qlprobe" "$$tmp/probe.go"; rmdir "$$tmp"' EXIT; \
	printf '%s\n' 'package main' 'import "fmt"' 'func main(){fmt.Println("QLab registry OK")}' > "$$tmp/probe.go"; \
	CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o "$$tmp/qlprobe" "$$tmp/probe.go"; \
	multipass transfer "$$tmp/qlprobe" integration/check-registry.py "$(VM):"; \
	multipass exec "$(VM)" -- sudo python3 check-registry.py "$(TENANT)" qlprobe
