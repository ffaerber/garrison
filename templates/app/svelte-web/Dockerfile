# Built by BuildKit for every push (.garrison/build.yaml): the tests
# (npm run check) run before the build, so a failing test means no image.
# Served by nginx as static files on 8080; the API is below /api on the
# same hostname, routed there by Traefik, not by this nginx.
FROM node:26-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY . .
RUN npm run check && npm run build

FROM nginxinc/nginx-unprivileged:1.31-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
