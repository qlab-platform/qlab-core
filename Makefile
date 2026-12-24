KEEP ?= 0
VM ?= qlab-k3s

.PHONY: test multipass multipass-keep shell build
test:
	go test ./...
	go vet ./...

multipass:
	QLAB_KEEP="$(KEEP)" QLAB_VM="$(VM)" go test -timeout 40m -tags multipass -count=1 -v ./integration

multipass-keep: KEEP=1
multipass-keep: multipass

shell:
	multipass shell "$(VM)"

build:
	CGO_ENABLED=0 GOOS=linux go build -o bootstrap ./cmd/bootstrap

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
