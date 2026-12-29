# The binary is static, so the image holds nothing else. Building on the build platform makes the arm images a
# cross-compile rather than an emulated build.
# Pinned by digest: the release publishes what this image builds, and a tag can be moved to another image. Update
# the digest along with the tag.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
# Before the platform's arguments, so that every platform shares this layer.
RUN go mod download
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION
COPY cmd ./cmd
COPY internal ./internal
# The build cache helps a local rebuild. The modules stay in the layer above rather than in a cache mount, which
# would hide them and is not kept between CI runs.
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w ${VERSION:+-X main.version=$VERSION}" -o /btproxy ./cmd/btproxy

FROM scratch
COPY LICENSE /LICENSE
COPY --from=build /btproxy /btproxy
# godbus defaults to /var/run/dbus, and this image has no /var/run link to /run.
ENV DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/dbus/system_bus_socket
ENTRYPOINT ["/btproxy"]
