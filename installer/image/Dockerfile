# What the image's page runs in, on the machine (build.sh): the installer's
# tools and this checkout. Its files become a folder of a Talos extension.
FROM alpine:3.25
ARG TALOS_VERSION KUBERNETES_VERSION
RUN apk add --no-cache bash coreutils curl openssl python3 tar grep sed gawk ca-certificates \
 && curl -fsSL -o /usr/local/bin/talosctl "https://github.com/siderolabs/talos/releases/download/$TALOS_VERSION/talosctl-linux-amd64" \
 && curl -fsSL -o /usr/local/bin/kubectl "https://dl.k8s.io/release/$KUBERNETES_VERSION/bin/linux/amd64/kubectl" \
 && chmod 755 /usr/local/bin/talosctl /usr/local/bin/kubectl \
 && mkdir -p /work /config /installer /host/var /garrison \
 && touch /host/sysrq-trigger
COPY garrison-setup /usr/local/bin/garrison-setup
COPY garrison/ /garrison/
