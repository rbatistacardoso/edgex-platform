FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/ascii-sim .

FROM alpine:3.21
COPY --from=builder /out/ascii-sim /ascii-sim
EXPOSE 9001
ENTRYPOINT ["/ascii-sim"]
