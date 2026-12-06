# Garrison's front end at app.<domain>: the Svelte app, built here and served
# as static files by nginx; it calls the API at api.<domain>. Built with the
# control plane (control-plane/ci/build.yaml); context: this directory.
FROM node:22-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
RUN npm run check && npm run build

FROM nginxinc/nginx-unprivileged:1.27-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
