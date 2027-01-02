# Built by BuildKit for every push (.garrison/build.yaml). The tests
# run here too, in the stage test: if they fail, there is no image. Go's
# module and build caches are cache mounts, kept by BuildKit between builds,
# so a small change rebuilds in seconds.
FROM golang:1.27-alpine AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# A folder is copied in a line of its own (COPY templates ./templates): in this
# one only what is inside it would arrive. The tests need every file too.
COPY *.go page.html ./

FROM source AS test
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go vet ./... && go test ./... && touch /tested

FROM source AS build
# Depends on the tests, so BuildKit runs them before it builds.
COPY --from=test /tested /tmp/tested
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /app .

FROM alpine:3.25
COPY --from=build /app /usr/local/bin/app
USER nobody
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/app"]
