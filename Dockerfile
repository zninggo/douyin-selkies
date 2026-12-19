# Douyin in a Selkies container: the official Douyin web page runs in a real
# Chrome inside Xvfb (signing + verification happen there), and a Go API
# process (douyin-selkies) exposes paced read/write calls to agents.

FROM golang:1.27.3 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/douyin-selkies ./cmd/douyin-selkies

FROM ghcr.io/selkies-project/selkies/base:main-ubuntu26.04@sha256:45b5ea7cf68e067a9ac118f6e4f865cd995ca97a10c66ec8223026e80ff37958

USER 0
SHELL ["/bin/sh", "-c"]
WORKDIR /tmp

LABEL org.opencontainers.image.title="douyin-selkies"
LABEL org.opencontainers.image.description="Douyin web session in a Selkies desktop, with a rate-limited Go API for read/write actions"
LABEL org.opencontainers.image.authors="zninggo"
LABEL org.opencontainers.image.source="https://github.com/zninggo/douyin-selkies"
LABEL org.opencontainers.image.licenses="Apache-2.0"

# Runtime deps: fonts/locale and Chrome shared libraries (no Go toolchain in final image).
RUN apt-get update && apt-get install -y --no-install-recommends \
        fonts-noto-cjk locales ca-certificates curl \
        libnss3 libatk1.0-0t64 libatk-bridge2.0-0t64 libcups2 libdrm2 \
        libxkbcommon0 libxcomposite1 libxdamage1 libxrandr2 libgbm1 libasound2t64 \
        libpango-1.0-0 libcairo2 libgtk-3-0t64 libx11-xcb1 \
    && localedef -i zh_CN -f UTF-8 zh_CN.UTF-8 \
    && rm -rf /var/lib/apt/lists/*

# Google Chrome (stable, amd64). Override CHROME_DEB_URL with a pinned versioned
# archive when upgrading intentionally so rebuilds do not jump Chrome versions.
ARG CHROME_DEB_URL="https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb"
RUN curl -fsSL --connect-timeout 30 --max-time 600 -o /tmp/chrome.deb "$CHROME_DEB_URL" \
    && (dpkg -i /tmp/chrome.deb || (apt-get update && apt-get install -f -y && dpkg -i /tmp/chrome.deb)) \
    && rm -f /tmp/chrome.deb

COPY --from=builder /out/douyin-selkies /usr/local/bin/douyin-selkies

# Selkies desktop settings (same shape as wechat-selkies).
ENV TITLE="Douyin-Selkies" \
    TZ="Asia/Shanghai" LANG="zh_CN.UTF-8" LANGUAGE="zh_CN:zh" LC_ALL="zh_CN.UTF-8" \
    HOME=/config \
    SELKIES_WM=true SELKIES_DESKTOP=true SELKIES_WM_MAXIMIZE=false \
    SELKIES_PELORUS=true SELKIES_PORT="" SELKIES_ENABLE_HTTPS=false SELKIES_HTTPS_PORT="" \
    SELKIES_ENABLE_BASIC_AUTH=true \
    DS_DATA_DIR=/config/douyin \
    DS_LISTEN=0.0.0.0:8790 \
    DS_CDP_URL=http://127.0.0.1:9222

RUN mkdir -p /config /etc/xdg/openbox /opt/douyin-selkies \
    && chown ubuntu:ubuntu /config && usermod -d /config ubuntu
COPY root/ /
RUN chmod +x /douyin-selkies-start /scripts/start.sh
VOLUME /config
WORKDIR /config
EXPOSE 3000 3001
HEALTHCHECK --interval=30s --timeout=5s --start-period=90s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8790/health >/dev/null || exit 1
ENTRYPOINT ["/douyin-selkies-start"]
