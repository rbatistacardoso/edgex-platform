FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=0.0.0-dev
RUN CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=${VERSION}" -o /out/device-ascii-stream ./cmd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /
COPY --from=builder /out/device-ascii-stream /device-ascii-stream
COPY --from=builder /src/cmd/res /res

USER 10001:10001
EXPOSE 59903
ENTRYPOINT ["/device-ascii-stream"]
