FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/device-ascii-stream ./cmd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /
COPY --from=builder /out/device-ascii-stream /device-ascii-stream
COPY --from=builder /src/cmd/res /res

EXPOSE 59903
ENTRYPOINT ["/device-ascii-stream"]
