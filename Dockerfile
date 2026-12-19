# Lightweight Douyin Web container: Xvfb + openbox + x11vnc + noVNC + real
# Google Chrome (with /dev/dri hardware rendering) + rate-limited Go API.

FROM golang:1.27.3 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/douyin-selkies ./cmd/douyin-selkies

FROM ghcr.io/selkies-project/selkies/base:main-ubuntu26.04@sha256:45b5ea7cf68e067a9ac118f6e4f865cd995ca97a10c66ec8223026e80ff37958 AS xvfb

FROM ubuntu:26.04

USER 0
ENV DEBIAN_FRONTEND=noninteractive
SHELL ["/bin/sh", "-c"]
WORKDIR /tmp

LABEL org.opencontainers.image.title="douyin-selkies"
LABEL org.opencontainers.image.description="Lightweight Douyin web session (Xvfb + noVNC + Chrome with GPU passthrough) and rate-limited Go API"
LABEL org.opencontainers.image.authors="zninggo"
LABEL org.opencontainers.image.source="https://github.com/zninggo/douyin-selkies"
LABEL org.opencontainers.image.licenses="Apache-2.0"

# Minimal runtime: virtual X11, tiny WM, VNC/noVNC, fonts/locale, Chrome deps,
# and Mesa/Intel DRI drivers for hardware WebGL when /dev/dri is passed through.
RUN apt-get update && apt-get install -y --no-install-recommends \
        xvfb openbox x11vnc novnc websockify x11-xserver-utils \
        fonts-noto-cjk locales ca-certificates curl util-linux \
        libegl1 libgl1 libgl1-mesa-dri libglx-mesa0 libegl-mesa0 mesa-vulkan-drivers intel-media-va-driver \
        libnss3 libatk1.0-0t64 libatk-bridge2.0-0t64 libcups2 libdrm2 \
        libxkbcommon0 libxcomposite1 libxdamage1 libxrandr2 libgbm1 libasound2t64 \
        libpango-1.0-0 libcairo2 libgtk-3-0t64 libx11-xcb1 libxss1 \
    && localedef -i zh_CN -f UTF-8 zh_CN.UTF-8 \
    && ln -sf /usr/share/novnc/vnc.html /usr/share/novnc/index.html \
    && rm -rf /var/lib/apt/lists/*

# Google Chrome (stable, amd64). Override CHROME_DEB_URL with a pinned versioned
# archive when upgrading intentionally so rebuilds do not jump Chrome versions.
ARG CHROME_DEB_URL="https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb"
RUN curl -fsSL --connect-timeout 30 --max-time 600 -o /tmp/chrome.deb "$CHROME_DEB_URL" \
    && (dpkg -i /tmp/chrome.deb || (apt-get update && apt-get install -f -y && dpkg -i /tmp/chrome.deb)) \
    && rm -f /tmp/chrome.deb

COPY --from=xvfb /usr/local/libexec/selkies/Xvfb /usr/local/bin/Xvfb-glamor
COPY --from=xvfb /usr/bin/xkbcomp /usr/bin/xkbcomp
COPY --from=xvfb /usr/share/X11/xkb /usr/share/X11/xkb
RUN ln -sf /usr/bin/xkbcomp /usr/local/bin/xkbcomp
COPY --from=builder /out/douyin-selkies /usr/local/bin/douyin-selkies

ENV TZ="Asia/Shanghai" \
    LANG="zh_CN.UTF-8" \
    LANGUAGE="zh_CN:zh" \
    LC_ALL="zh_CN.UTF-8" \
    HOME=/config \
    DISPLAY=:20 \
    DS_DATA_DIR=/config/douyin \
    DS_LISTEN=0.0.0.0:8790 \
    DS_CDP_URL=http://127.0.0.1:9222 \
    NOVNC_PORT=6080

RUN mkdir -p /config /opt/douyin-selkies \
    && chown ubuntu:ubuntu /config && usermod -d /config ubuntu
COPY root/douyin-selkies-start /douyin-selkies-start
RUN chmod +x /douyin-selkies-start
VOLUME /config
WORKDIR /config
EXPOSE 6080 8790
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8790/health >/dev/null || exit 1
ENTRYPOINT ["/douyin-selkies-start"]
