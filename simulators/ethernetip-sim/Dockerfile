FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/ethernetip-sim .

FROM alpine:3.21
COPY --from=builder /out/ethernetip-sim /ethernetip-sim
EXPOSE 44818/tcp 44818/udp
ENTRYPOINT ["/ethernetip-sim"]
