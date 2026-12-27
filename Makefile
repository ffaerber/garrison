# Go runs in a container so the host needs only Docker. Set GO=go to use a local toolchain.
# The tests of the Git server (internal/gitserver) need git: the image is Go's
# with git added, built once (test/go.Dockerfile).
GO_BASE ?= golang:1.27-alpine
GO_IMAGE ?= garrison-go:1.27
GO ?= docker run --rm -u $(shell id -u):$(shell id -g) -v $(CURDIR):/src -w /src \
	-v garrison-gocache:/cache -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e CGO_ENABLED=0 $(GO_IMAGE) go

# Docker makes a new volume root's: hand it to this user once, as the
# container runs as them. Skipped with a local toolchain.
GO_CACHE_OWNER = docker run --rm -v garrison-gocache:/cache $(GO_IMAGE) chown $(shell id -u):$(shell id -g) /cache

.PHONY: test check build image tidy golden cache evals release
cache:
ifneq ($(GO),go)
	@docker build -q -t $(GO_IMAGE) --build-arg BASE=$(GO_BASE) - < test/go.Dockerfile >/dev/null
	@$(GO_CACHE_OWNER)
endif

test: cache
	$(GO) vet ./...
	$(GO) test ./...

# check: what needs no VM, in a minute (test/check.sh). The test on
# machines is test/vm/steps.sh: the modules a change touches, or --all.
check: cache
	@test/check.sh

# evals: what the agents decide, each case several times on the real LLM,
# in sandboxes on this machine's Docker; a few minutes, no VM
# (test/evals.sh). make evals AGENT=commander, CASE=regexp, RUNS=10.
evals: cache
	@test/evals.sh -out bin/evals $(if $(AGENT),-agent $(AGENT)) $(if $(CASE),-case '$(CASE)') $(if $(RUNS),-runs $(RUNS))

build: cache
	$(GO) build -o bin/garrison ./control-plane/cmd/garrison
	$(GO) build -o bin/garrison-setup ./control-plane/cmd/garrison-setup

# image: Garrison's install image, bin/garrison.iso, for a USB stick
# (installer/image/build.sh; docs/talos.md, "The install image").
image:
	@installer/image/build.sh

tidy: cache
	$(GO) mod tidy

golden: cache
	$(GO) test ./control-plane/internal/render -update

# release: the files of a release of this checkout (docs/releases.md), in
# bin/release/VERSION/, for `gh release create VERSION bin/release/VERSION/*`.
release:
	@test -n "$(VERSION)" || { echo "make release VERSION=v1.2.3" >&2; exit 2; }
	@installer/release.sh $(VERSION) bin/release/$(VERSION)
