FROM node:22-alpine
WORKDIR /opt/ci-lint
COPY ci/lint/package.json ci/lint/package-lock.json ./
RUN npm ci --ignore-scripts
COPY frontend/package.json frontend/package-lock.json /opt/frontend/
RUN cd /opt/frontend && npm ci --ignore-scripts && rm -rf node_modules
ENV NODE_PATH=/opt/ci-lint/node_modules
