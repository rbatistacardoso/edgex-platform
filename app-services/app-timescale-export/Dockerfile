FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The SDK's store-and-forward refuses to start unless SDKVersion is stamped (default 0.0.0 is
# "older" than its own tables), so stamp it from go.mod. VERSION is this app's release version.
ARG VERSION=0.0.0-dev
RUN SDK=$(go list -m -f '{{.Version}}' github.com/edgexfoundry/app-functions-sdk-go/v4 | sed 's/^v//') && \
    CGO_ENABLED=0 go build -ldflags="-s -w \
      -X github.com/edgexfoundry/app-functions-sdk-go/v4/internal.SDKVersion=$SDK \
      -X github.com/edgexfoundry/app-functions-sdk-go/v4/internal.ApplicationVersion=$VERSION" \
      -o /out/app-timescale-export ./cmd

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /
COPY --from=builder /out/app-timescale-export /app-timescale-export
COPY --from=builder /src/cmd/res /res

USER 10001:10001
EXPOSE 59741
ENTRYPOINT ["/app-timescale-export"]
