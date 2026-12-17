# Go runs in a container so the host needs only Docker. Set GO=go to use a local toolchain.
GO_IMAGE ?= golang:1.27-alpine
GO ?= docker run --rm -u $(shell id -u):$(shell id -g) -v $(CURDIR):/src -w /src \
	-v garrison-gocache:/cache -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e CGO_ENABLED=0 $(GO_IMAGE) go

# Docker makes a new volume root's: hand it to this user once, as the
# container runs as them. Skipped with a local toolchain.
GO_CACHE_OWNER = docker run --rm -v garrison-gocache:/cache $(GO_IMAGE) chown $(shell id -u):$(shell id -g) /cache

.PHONY: test check build tidy golden cache evals release
cache:
ifneq ($(GO),go)
	@$(GO_CACHE_OWNER)
endif

test: cache
	$(GO) vet ./...
	$(GO) test ./...

# check: what needs no VM, in a minute (test/check.sh). The test on
# machines is test/vm/steps.sh: its quick tier, or --full.
check: cache
	@test/check.sh

# evals: what the agents decide, each case several times on the real LLM,
# in sandboxes on this machine's Docker; a few minutes, no VM
# (test/evals.sh). make evals AGENT=commander, CASE=regexp, RUNS=10.
evals: cache
	@test/evals.sh -out bin/evals $(if $(AGENT),-agent $(AGENT)) $(if $(CASE),-case '$(CASE)') $(if $(RUNS),-runs $(RUNS))

build: cache
	$(GO) build -o bin/garrison ./control-plane/cmd/garrison

tidy: cache
	$(GO) mod tidy

golden: cache
	$(GO) test ./control-plane/internal/render -update

# release: the files of a release of this checkout (docs/releases.md), in
# bin/release/VERSION/, for `gh release create VERSION bin/release/VERSION/*`.
release:
	@test -n "$(VERSION)" || { echo "make release VERSION=v1.2.3" >&2; exit 2; }
	@installer/release.sh $(VERSION) bin/release/$(VERSION)
