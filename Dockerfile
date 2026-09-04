# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS verify
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN test -z "$(gofmt -l .)"
RUN go test ./...
RUN go vet ./...

FROM verify AS build
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/watchtower ./cmd/watchtower

FROM scratch
COPY --from=verify /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/watchtower /watchtower
USER 65532:65532
ENTRYPOINT ["/watchtower"]
