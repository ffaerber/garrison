# The agents' sandbox: one container per chat, started by the agent service
# (control-plane/internal/sandbox). Built with the control plane by its
# workflow; context: this folder.
FROM node:26-alpine3.25
# What agents work with besides Pi's own tools.
RUN apk add --no-cache bash git ripgrep fd curl jq
# Go: the app templates are written in it, and each new sandbox spent its
# first minutes, and half its turn's tool calls, on installing it.
RUN apk add --no-cache go
WORKDIR /opt/garrison
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --no-audit --no-fund && ln -s /opt/garrison/node_modules/.bin/pi /usr/local/bin/pi
# What only some agents need is not here but in an image of their own, made of
# this one and the packages of their agent.yaml (agentapi/images.go): the
# scout's browser, which the command web drives (web.mjs), the designer's
# ffmpeg. PACKAGES adds some here, for the evals, whose agents share one image.
ARG PACKAGES=""
RUN [ -z "$PACKAGES" ] || apk add --no-cache $PACKAGES
COPY garrison.ts start.sh web.mjs slim.mjs session.mjs ./
RUN ln -s /opt/garrison/web.mjs /usr/local/bin/web && chmod 755 web.mjs
# The extension imports Pi's packages from here.
ENV NODE_PATH=/opt/garrison/node_modules PI_OFFLINE=1
# The image's own unprivileged user.
RUN mkdir -p /data && chown node:node /data
USER node
VOLUME /data
ENTRYPOINT ["/bin/sh", "/opt/garrison/start.sh"]
