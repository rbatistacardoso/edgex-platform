FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/edgex-config-sync .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 appuser
WORKDIR /
COPY --from=builder /out/edgex-config-sync /edgex-config-sync
VOLUME ["/profiles", "/config"]

USER 10001:10001
ENTRYPOINT ["/edgex-config-sync"]
