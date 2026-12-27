# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS build
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
    -o /out/raidcal ./cmd/raidcal

# Assemble the minimal runtime root filesystem in the build stage. A
# bare scratch image has no TLS roots, timezone database, users or /tmp.
RUN mkdir -p \
      /rootfs/etc/ssl/certs \
      /rootfs/usr/share \
      /rootfs/tmp \
      /rootfs/var/lib/raidcal \
    && cp /etc/ssl/certs/ca-certificates.crt /rootfs/etc/ssl/certs/ \
    && cp -r /usr/share/zoneinfo /rootfs/usr/share/zoneinfo \
    && printf '%s\n' \
      'root:x:0:0:root:/root:/sbin/nologin' \
      'raidcal:x:65532:65532:raidcal:/var/lib/raidcal:/sbin/nologin' \
      > /rootfs/etc/passwd \
    && printf '%s\n' \
      'root:x:0:' \
      'raidcal:x:65532:' \
      > /rootfs/etc/group \
    && chown 65532:65532 /rootfs/var/lib/raidcal \
    && chmod 1777 /rootfs/tmp

FROM scratch

COPY --from=build /out/raidcal /raidcal
COPY --from=build /rootfs/ /

USER 65532:65532
WORKDIR /var/lib/raidcal
ENV TZ=UTC TMPDIR=/tmp

LABEL org.opencontainers.image.title="ts6-calbot" \
      org.opencontainers.image.description="Raid/event calendar bot for TeamSpeak 6" \
      org.opencontainers.image.source="https://github.com/lordaeron-priv/ts6-calbot" \
      org.opencontainers.image.licenses="GPL-3.0-only"

ENTRYPOINT ["/raidcal", "-config", "/etc/raidcal/config.yaml"]
