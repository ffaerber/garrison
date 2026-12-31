# The game of the scenario play (test/e2e/scenarios/play.sh).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod main.go ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -trimpath -o /app .

FROM alpine:3.25
COPY --from=build /app /usr/local/bin/app
USER nobody
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/app"]
