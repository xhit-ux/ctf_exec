ARG BUILD_IMAGE=ctf-exec/ci-node:22
ARG RUNTIME_IMAGE=nginx:stable-alpine
FROM ${BUILD_IMAGE} AS build
ARG VITE_TURNSTILE_SITE_KEY
ARG VITE_WS_DEBUG
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --offline
COPY frontend/ ./
RUN npm run build

FROM ${RUNTIME_IMAGE}
COPY deployments/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /src/frontend/dist/ /usr/share/nginx/html/
