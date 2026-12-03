FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/modbus-sim .

FROM alpine:3.21
COPY --from=builder /out/modbus-sim /modbus-sim
EXPOSE 5020
ENTRYPOINT ["/modbus-sim"]
