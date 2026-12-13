# ── Build ─────────────────────────────────────────────────────────────────────
FROM golang:1.24-bookworm AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
ARG BUILD_DATE=
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION} -X 'main.buildDate=${BUILD_DATE}'" \
      -o /out/media-watcher ./cmd/media-watcher

# ── Runtime: offizielles FileBot-Image + ffmpeg + unrar ──────────────────────
FROM rednoah/filebot:latest
USER root
# unrar liegt bei Ubuntu in "multiverse"; falls nicht verfügbar, wird unar genommen
# (media-watcher erkennt das automatisch, tools.extractor = "auto").
RUN set -eux; \
    if [ -f /etc/apt/sources.list.d/ubuntu.sources ]; then \
      sed -i 's/^Components: .*/Components: main restricted universe multiverse/' /etc/apt/sources.list.d/ubuntu.sources; \
    fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends ffmpeg ca-certificates; \
    apt-get install -y --no-install-recommends unrar || apt-get install -y --no-install-recommends unar; \
    rm -rf /var/lib/apt/lists/*

COPY --from=build /out/media-watcher /usr/local/bin/media-watcher
COPY config.example.json /usr/share/media-watcher/config.example.json
COPY assets/icon.png /usr/share/media-watcher/icon.png

# Unraid-Standard: nobody:users
ENV PUID=99 PGID=100 MW_CONFIG=/config/config.json
VOLUME ["/config", "/data"]
EXPOSE 8080
# run-as-user stammt aus dem FileBot-Image und wechselt auf PUID/PGID
ENTRYPOINT ["/opt/bin/run-as-user", "/usr/local/bin/media-watcher"]
