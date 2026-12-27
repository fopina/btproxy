# The binary is static, so the image holds nothing else. Building on the build platform makes the arm images a
# cross-compile rather than an emulated build.
# Pinned by digest: the release publishes what this image builds, and a tag can be moved to another image. Update
# the digest along with the tag.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w ${VERSION:+-X main.version=$VERSION}" -o /btproxy ./cmd/btproxy

FROM scratch
COPY LICENSE /LICENSE
COPY --from=build /btproxy /btproxy
# godbus defaults to /var/run/dbus, and this image has no /var/run link to /run.
ENV DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/dbus/system_bus_socket
ENTRYPOINT ["/btproxy"]
