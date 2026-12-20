# Built by BuildKit for every push (.garrison/build.yaml). The tests run
# here too, in the stage test: if they fail, there is no image. The image
# holds the app and its end-to-end tests (e2e/), which the stack runs
# after each deploy, against the environment: /usr/local/bin/e2e.
FROM golang:1.27-alpine AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY *.go ./
COPY migrations migrations
COPY e2e e2e

FROM source AS test
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go vet ./... && go vet -tags e2e ./e2e && go test ./... && touch /tested

FROM source AS build
# Depends on the tests, so BuildKit runs them before it builds.
COPY --from=test /tested /tmp/tested
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /app . && \
    CGO_ENABLED=0 go test -c -tags e2e -trimpath -o /e2e ./e2e

FROM alpine:3.25
COPY --from=build /app /usr/local/bin/app
COPY --from=build /e2e /usr/local/bin/e2e
USER nobody
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/app"]
