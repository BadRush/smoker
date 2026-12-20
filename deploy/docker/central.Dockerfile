FROM golang:alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download && rm -rf /go/pkg/mod/cache/download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

ARG SMOKER_VERSION=""
RUN LDFLAGS="-s -w"; \
    if [ -n "$SMOKER_VERSION" ]; then LDFLAGS="$LDFLAGS -X smoker/internal/version.Version=$SMOKER_VERSION"; fi; \
    CGO_ENABLED=0 GOOS=linux \
    go build -p 2 -trimpath -ldflags="$LDFLAGS" -o /out/central ./cmd/central \
    && rm -rf /root/.cache/go-build /tmp/go-build*

FROM alpine:latest AS runtime
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 65532 nonroot

WORKDIR /app
COPY --from=builder /out/central /app/central

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/central"]
