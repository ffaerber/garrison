# A unit's file browser: ffaerber/filebrowser over its media library, behind
# Garrison's gate (garrison gate), which takes only requests that came
# through the sign-in, names the person to the file browser in a header,
# and lets only the unit's people change files. The file browser listens
# on the container's loopback alone, so nothing else reaches it. Built with
# the control plane (control-plane/ci/build.yaml); context: the repo root.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY templates ./templates
COPY schemas ./schemas
COPY control-plane ./control-plane
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /garrison ./control-plane/cmd/garrison

# The file browser's statically linked release, checked against its
# SHA256SUMS.
FROM alpine:3.25 AS filebrowser
ARG TARGETARCH
ARG FB_VERSION=v0.3.0
RUN case "$TARGETARCH" in \
      amd64|"") arch=x86_64 sum=c77a7ddec58b5aa7cf2ddf4cde6950a712bbc27770133503b6b6102dbcae7c5a ;; \
      arm64) arch=aarch64 sum=e7c5474b557b01204de174d3e8065f4cd35f7054c55653b1fee4e8679bb396ea ;; \
      *) echo "no file browser for $TARGETARCH" >&2; exit 1 ;; \
    esac \
 && name=filebrowser-$FB_VERSION-$arch-unknown-linux-musl \
 && wget -qO /tmp/fb.tar.gz "https://github.com/ffaerber/filebrowser/releases/download/$FB_VERSION/$name.tar.gz" \
 && echo "$sum  /tmp/fb.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/fb.tar.gz -C /tmp \
 && install -m 755 "/tmp/$name/filebrowser" /filebrowser

FROM alpine:3.25
COPY --from=build /garrison /usr/local/bin/garrison
COPY --from=filebrowser /filebrowser /usr/local/bin/filebrowser
COPY files/start.sh /start.sh
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s CMD wget -qO /dev/null http://127.0.0.1:8081/api/health || exit 1
ENTRYPOINT ["/bin/sh", "/start.sh"]
