FROM golang:1.26-alpine
RUN apk add --no-cache git
WORKDIR /opt/go-deps
COPY backend/go.mod backend/go.sum ./
RUN go mod download
ENV GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
