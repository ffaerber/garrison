# Built by the platform's runner from the repo garrison/control-plane (control-plane/ci/build.yaml, the repo's .garrison/build.yaml).
# Context: the repo root, which holds go.mod, schemas/, templates/ and control-plane/.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# Cache mounts: Go's module and build caches stay in the Docker daemon's
# BuildKit between builds, so a small change compiles in seconds.
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY schemas ./schemas
COPY templates ./templates
COPY control-plane ./control-plane
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /garrison ./control-plane/cmd/garrison

# git-daemon holds git http-backend, through which the Git server serves
# repos (internal/gitserver). kubectl applies the platform's stacks; the Docker CLI still deploys apps
# (until they move to Kubernetes too); git follows the platform repo; nsenter
# runs ZFS commands on the host; sops and age encrypt the units' secrets
# (the dashboard) and decrypt them (the deployer, which alone has the keys).
# tini is PID 1 and reaps orphans: git leaves helpers behind (git-remote-http
# of a fetch cut short, detached auto-maintenance), and garrison as PID 1
# never waited for them, so the deployer gathered zombies until fork failed.
# restic sends the machines' data off-site, encrypted.
FROM docker:29-cli
RUN apk add --no-cache git git-daemon docker-cli util-linux-misc sops age tini kubectl restic
COPY --from=build /garrison /usr/local/bin/garrison
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/garrison"]
