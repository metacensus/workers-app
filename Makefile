.PHONY: install-tools-gen install-tools-lint proto mocks gen lint-proto-check twf-check fmt fmt-check generated-paths vet test test-race lint vuln tidy-check check image run shared release-guard

.DEFAULT_GOAL := help

# Read out of go.mod so no copy can drift from what CI's setup-go uses.
GEN_TOOLCHAIN := go$(shell sed -n 's/^go //p' go.mod | head -1)
ifeq ($(GEN_TOOLCHAIN),go)
$(error could not read the Go version from go.mod; refusing to run unpinned)
endif
TOOL_PATH := PATH="$(CURDIR)/.bin:$$PATH"

GOLANGCI_LINT_VERSION := v2.14.0
WORKFLOWCHECK_VERSION := v0.7.0
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
# Run through npx at this version, as workers-chain does, so no install step can drift.
TWF_VERSION := 0.17.0
TWF := npx -y @temporal-architect/twf@$(TWF_VERSION)
IMAGE ?= metacensus/workers-app-seed:local

# help, hooks, latest and release come from metacensus/skills' make/release.mk
# at this commit; make fetches it into the gitignored .shared/ when it is missing.
SHARED_REF      := 7e91843ab5a55d55c1b59f9fd2898996aa083c40
SHARED          := .shared/$(SHARED_REF)
HOOKS_DIR       := .githooks
RELEASE_CONFIRM := About to tag and push $$TAG.
# No default: a release names its TYPE or VERSION.
TYPE            ?=
-include $(SHARED)/release.mk

## shared — fetch the shared make fragment at SHARED_REF
shared: $(SHARED)/release.mk

$(SHARED)/release.mk:
	mkdir -p $(@D) && curl -fsSL https://raw.githubusercontent.com/metacensus/skills/$(SHARED_REF)/make/release.mk -o $@.tmp && mv $@.tmp $@

## install-tools-gen — install buf, protoc plugins and mockery from tools/go.mod into .bin
install-tools-gen:
	@mkdir -p .bin
	@cd tools && GOWORK=off GOTOOLCHAIN=$(GEN_TOOLCHAIN) GOBIN=$(CURDIR)/.bin go install tool

## install-tools-lint — install golangci-lint and workflowcheck into .bin
install-tools-lint: install-tools-gen
	@test -x $(CURDIR)/.bin/golangci-lint || \
		GOTOOLCHAIN=$(GEN_TOOLCHAIN) GOBIN=$(CURDIR)/.bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	@test -x $(CURDIR)/.bin/workflowcheck || \
		GOTOOLCHAIN=$(GEN_TOOLCHAIN) GOBIN=$(CURDIR)/.bin go install go.temporal.io/sdk/contrib/tools/workflowcheck@$(WORKFLOWCHECK_VERSION)

## proto — regenerate protobuf code
proto: install-tools-gen
	@$(TOOL_PATH) buf generate

## mocks — regenerate mocks
mocks: install-tools-gen
	@GOWORK=off GOTOOLCHAIN=$(GEN_TOOLCHAIN) $(TOOL_PATH) mockery

## gen — proto + mocks
gen: proto mocks

## lint-proto-check — buf lint and format check
lint-proto-check: install-tools-gen
	@$(TOOL_PATH) buf lint
	@$(TOOL_PATH) buf format -d --exit-code

## twf-check — the design in twf/ checks clean
twf-check:
	@$(TWF) check twf

## fmt — rewrite with gofmt (skip gen/)
fmt:
	@gofmt -w $$(git ls-files '*.go' | grep -v '^gen/')

## fmt-check — fail if gofmt would change anything (skip gen/)
fmt-check:
	@test -z "$$($$(GOTOOLCHAIN=$(GEN_TOOLCHAIN) go env GOROOT)/bin/gofmt -l $$(git ls-files '*.go' | grep -v '^gen/') | tee /dev/stderr)" || (echo 'gofmt dirty; run make fmt' && exit 1)

## vet — go vet
vet:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go vet ./...

## test — unit tests
test:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go test ./...

## test-race — unit tests under the race detector
test-race:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go test -race -count=1 ./...

## lint — proto lint, fmt check, vet, golangci-lint, workflowcheck
lint: lint-proto-check install-tools-lint vet
	@$(MAKE) fmt-check
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) $(TOOL_PATH) golangci-lint run ./...
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) $(TOOL_PATH) workflowcheck -config workflowcheck.config.yaml ./...

## vuln — govulncheck over the module
vuln:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go run $(GOVULNCHECK) ./...

## tidy-check — go mod tidy leaves both modules unchanged
tidy-check:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go mod tidy
	@cd tools && GOWORK=off GOTOOLCHAIN=$(GEN_TOOLCHAIN) go mod tidy
	@git diff --exit-code -- go.mod go.sum tools/go.mod tools/go.sum || (echo 'go.mod dirty; run go mod tidy' && exit 1)

## check — everything CI gates: lint, generated code fresh, twf, tidy, tests (the embedded datasets among them)
check: shared lint
	@$(TOOL_PATH) buf generate
	@git diff --exit-code -- gen proto || (echo 'proto gen dirty; run make proto' && exit 1)
	@GOWORK=off GOTOOLCHAIN=$(GEN_TOOLCHAIN) $(TOOL_PATH) mockery
	@git diff --exit-code -- mocks || (echo 'mocks dirty; run make mocks' && exit 1)
	@$(MAKE) twf-check
	@$(MAKE) tidy-check
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go test -race -count=1 ./...

# What `gen` writes, named once so the pre-commit hook and `gen` agree.
generated-paths:
	@echo gen proto/README.md mocks

## image — build the seed worker's image as IMAGE, stamped VERSION (default: the commit)
image:
	docker build --build-arg VERSION=$${VERSION:-$$(git rev-parse --short HEAD)} -f cmd/workers/seed/Dockerfile -t $(IMAGE) .

## run — run the seed worker on this machine; README.md, "Run it locally", names its environment
run:
	@GOTOOLCHAIN=$(GEN_TOOLCHAIN) go run ./cmd/workers/seed

## release-guard — fetch origin's tags, then refuse a release while the tree is dirty or HEAD is off origin/main
release-guard:
	@set -e; \
	git fetch -q --tags origin main; \
	if [ -n "$$(git status --porcelain)" ]; then \
		echo "Error: working tree is dirty; commit or clean it before releasing"; \
		exit 1; \
	fi; \
	if ! git merge-base --is-ancestor HEAD origin/main; then \
		echo "Error: HEAD is not on origin/main; refusing to tag"; \
		exit 1; \
	fi
