# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS build

WORKDIR /src/go

COPY go/go.mod ./go.mod
RUN go mod download

COPY go/ ./

ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/cf-worker-ai ./cmd/server

FROM alpine:3.22

RUN apk add --no-cache ca-certificates \
    && addgroup -S gateway \
    && adduser -S -G gateway gateway

COPY --from=build /out/cf-worker-ai /usr/local/bin/cf-worker-ai

USER gateway
ENV PORT=8080
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/cf-worker-ai"]
