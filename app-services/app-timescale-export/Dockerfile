FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/app-timescale-export ./cmd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /
COPY --from=builder /out/app-timescale-export /app-timescale-export
COPY --from=builder /src/cmd/res /res

EXPOSE 59741
ENTRYPOINT ["/app-timescale-export"]
