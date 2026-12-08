FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/ascii-sim .

FROM alpine:3.21
RUN adduser -D -H -u 10001 appuser
COPY --from=builder /out/ascii-sim /ascii-sim
USER 10001:10001
EXPOSE 9001
ENTRYPOINT ["/ascii-sim"]
