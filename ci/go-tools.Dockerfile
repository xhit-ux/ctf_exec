FROM golang:1.26-alpine
RUN --mount=from=lint_release,source=.,target=/opt/lint-release,ro \
    cd /opt/lint-release && \
    printf '%s  %s\n' 200c5b7503f67b59a6743ccf32133026c174e272b930ee79aa2aa6f37aca7ef1 golangci-lint-2.11.4-linux-amd64.tar.gz | sha256sum -c - && \
    tar -xzf golangci-lint-2.11.4-linux-amd64.tar.gz -O golangci-lint-2.11.4-linux-amd64/golangci-lint > /usr/local/bin/golangci-lint && \
    chmod 0755 /usr/local/bin/golangci-lint
RUN apk add --no-cache git python3 mariadb-client mariadb-connector-c
WORKDIR /opt/go-deps
COPY backend/go.mod backend/go.sum ./
RUN go mod download
ENV GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
RUN apk add --no-cache socat
