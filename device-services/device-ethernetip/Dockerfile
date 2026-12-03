FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/device-ethernetip ./cmd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /
COPY --from=builder /out/device-ethernetip /device-ethernetip
COPY --from=builder /src/cmd/res /res

EXPOSE 59902
ENTRYPOINT ["/device-ethernetip"]
