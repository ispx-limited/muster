# muster: one static binary on a scratch image. The compile runs on the
# build machine's own architecture; Go cross-compiles, so an arm64 image
# needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/muster/go.mod cmd/muster/go.sum cmd/muster/
RUN cd cmd/muster && go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN cd cmd/muster && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /muster .

# The binary alone, for `--output type=local`.
FROM scratch AS binary
COPY --from=build /muster /muster

FROM scratch
COPY --from=build /muster /muster
USER 65532:65532
VOLUME /data
EXPOSE 7547 8443 8080
ENTRYPOINT ["/muster"]
CMD ["-config", "/etc/muster/muster.yaml"]
