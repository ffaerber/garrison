# Go with git, for `make test`: the Git server's tests run git (Makefile).
ARG BASE=golang:1.27-alpine
FROM ${BASE}
RUN apk add --no-cache git git-daemon
