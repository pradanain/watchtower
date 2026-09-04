# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS verify
WORKDIR /src
COPY go.mod ./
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
COPY --from=build /out/watchtower /watchtower
USER 65532:65532
ENTRYPOINT ["/watchtower"]
