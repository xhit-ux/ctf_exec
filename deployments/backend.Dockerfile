ARG BUILD_IMAGE=ctf-exec/ci-go:1.26
ARG RUNTIME_IMAGE=docker:28-cli
FROM ${BUILD_IMAGE} AS build
WORKDIR /src/backend
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/ctf-exec .

FROM ${RUNTIME_IMAGE}
WORKDIR /app/backend
COPY --from=build /out/ctf-exec /usr/local/bin/ctf-exec
COPY db/final.sql /app/db/final.sql
COPY static/ /app/static/
ENTRYPOINT ["/usr/local/bin/ctf-exec"]
