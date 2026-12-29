# Built by BuildKit for every push (.garrison/build.yaml): the tests
# (npm run check) run before the build, so a failing test means no image.
# Served by nginx as static files on 8080; the API is at an address of its
# own (API_URL), which the browser calls, not this nginx.
FROM node:26-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY . .
RUN npm run check && npm run build

FROM nginxinc/nginx-unprivileged:1.31-alpine
ENV API_URL=/api/ NGINX_ENVSUBST_FILTER=^API_URL$
COPY nginx.conf.template /etc/nginx/templates/default.conf.template
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
