FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/edgex-config-sync .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
WORKDIR /
COPY --from=builder /out/edgex-config-sync /edgex-config-sync
VOLUME ["/profiles", "/config"]

ENTRYPOINT ["/edgex-config-sync"]
