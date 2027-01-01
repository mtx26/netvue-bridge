# Every RUN executes on the build machine (BUILDPLATFORM) and cross-compiles for
# TARGETARCH (amd64 or arm64): no emulation, and one recipe for both images.
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS build
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The CI passes X.Y.Z for a release, else the commit; GET /api/v1/status reports it.
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH \
    go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X github.com/mtx26/netvue-bridge/internal/manager.Version=${VERSION}" \
    -o /out/netvue-bridge ./cmd/netvue-bridge \
    && mkdir /out/data
# Licence texts of what the binary holds: this project, Go's standard library
# and each module compiled in.
RUN mkdir -p /out/licenses/go && cp LICENSE /out/licenses/ \
    && cp "$(go env GOROOT)/LICENSE" /out/licenses/go/ \
    && GOOS=linux GOARCH=$TARGETARCH go list -deps \
      -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' \
      ./cmd/netvue-bridge > /tmp/modules \
    && sort -u /tmp/modules | while read -r path dir; do \
      mkdir -p "/out/licenses/$path" && cp -R "$dir"/LICENSE* "/out/licenses/$path/" || exit 1; \
    done

# Minimal static LGPL FFmpeg: the raw PCM -> AAC-LC/ADTS encode of the
# microphone (internal/manager/opus_aac.go; Opus is decoded in Go), the copy
# of an RTSP stream to fragmented MP4 for the web live view, and a keyframe to
# JPEG for the web page's stills (internal/manager/web.go). Debian's full
# ffmpeg package made up most of the image.
# No assembly at all: without the external one (no nasm here), the inline
# one left alone made the scaler stripe every image it resized (#190).
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS ffmpeg
ARG TARGETARCH
WORKDIR /ffmpeg
RUN case "$TARGETARCH" in \
      amd64) arch=x86_64 ;; \
      arm64) arch=aarch64 ;; \
      *) echo "unsupported TARGETARCH $TARGETARCH" >&2; exit 1 ;; \
    esac \
    && if [ "$(dpkg --print-architecture)" != "$TARGETARCH" ]; then \
      printf '%s\n' \
        'deb http://snapshot.debian.org/archive/debian/20261105T000000Z bookworm main' \
        > /etc/apt/sources.list \
      && rm -f /etc/apt/sources.list.d/debian.sources \
      && apt-get -o Acquire::Check-Valid-Until=false update \
      && apt-get install -y --no-install-recommends \
        "gcc-$(echo "$arch" | tr _ -)-linux-gnu" "libc6-dev-$TARGETARCH-cross"; \
    fi \
    && curl -fsSLo ffmpeg.tar.gz https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.gz \
    && echo 'ee4c6b542568921eb9bc2e9bdecb269df45223ed73e407bf8123dd0121aa5e9d  ffmpeg.tar.gz' | sha256sum -c - \
    && tar -xzf ffmpeg.tar.gz --strip-components=1 \
    && ./configure --disable-everything --disable-autodetect --disable-doc \
      --disable-ffplay --disable-ffprobe --disable-x86asm --disable-inline-asm \
      --enable-protocol=pipe --enable-demuxer=pcm_s16le --enable-decoder=pcm_s16le \
      --enable-encoder=aac --enable-muxer=adts --enable-filter=aresample \
      --enable-network --enable-protocol=tcp --enable-demuxer=rtsp \
      --enable-parser=h264,aac --enable-muxer=mp4 \
      --enable-decoder=h264 --enable-filter=scale --enable-encoder=mjpeg --enable-muxer=mjpeg \
      --enable-cross-compile --cross-prefix="$arch-linux-gnu-" \
      --arch="$arch" --target-os=linux --extra-ldflags=-static \
    && make -j"$(nproc)" ffmpeg

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
# No RUN here: the target image needs no emulation.
# A new volume on /data takes this owner: the saved cameras (NETVUE_CAMERAS_FILE).
COPY --from=build --chown=10001:10001 /out/data /data
COPY --from=ffmpeg /ffmpeg/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg /ffmpeg/COPYING.LGPLv2.1 /ffmpeg/LICENSE.md /usr/share/licenses/ffmpeg/
COPY --from=build /out/netvue-bridge /netvue-bridge
COPY --from=build /out/licenses /usr/share/licenses/netvue-bridge
# The Netvue cloud is reached over HTTPS: Go reads this root bundle.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /usr/share/doc/ca-certificates/copyright /usr/share/licenses/ca-certificates/copyright
LABEL org.opencontainers.image.source="https://github.com/mtx26/netvue-bridge"
USER 10001:10001
VOLUME /data
# start-period covers the 30 s wait for the RTSP port during a stack update.
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s --retries=3 \
    CMD ["/netvue-bridge", "healthcheck"]
STOPSIGNAL SIGTERM
ENTRYPOINT ["/netvue-bridge"]
