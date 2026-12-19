#!/bin/bash
# Runs from Openbox autostart once the Selkies X display is up.

export DISPLAY="${DISPLAY:-:20}"
export DS_DATA_DIR="${DS_DATA_DIR:-/config/douyin}"
export DS_LISTEN="${DS_LISTEN:-0.0.0.0:8790}"
export DS_CDP_URL="${DS_CDP_URL:-http://127.0.0.1:9222}"

# Clear stale Singleton* locks left behind when the container is recreated with a new hostname.
rm -f /config/chrome-profile/SingletonLock /config/chrome-profile/SingletonCookie /config/chrome-profile/SingletonSocket

# Check for a DRI render node so operators know whether Chrome gets hardware
# WebGL or is likely to fall back to SwiftShader software rendering.
if ls /dev/dri/renderD* >/dev/null 2>&1; then
    echo "[gpu] detected render node(s): $(ls /dev/dri/renderD* | tr '\n' ' ')" >>/tmp/chrome.log
else
    echo "[gpu] warn: no /dev/dri/renderD* found; Chrome will likely fall back to SwiftShader software rendering" >>/tmp/chrome.log
fi

# The real Douyin page in Chrome is the signing and verification host.
# --no-sandbox is required inside unprivileged containers.
nohup /usr/bin/google-chrome-stable \
    --no-sandbox --no-first-run --disable-dev-shm-usage \
    --remote-debugging-port=9222 --remote-debugging-address=127.0.0.1 \
    --user-data-dir=/config/chrome-profile \
    --window-size=1920,1080 --window-position=0,0 \
    --lang=zh-CN --force-device-scale-factor=1 \
    "https://www.douyin.com/user/self" >>/tmp/chrome.log 2>&1 &

# Wait for CDP, then start the rate-limited API surface.
(
    for i in $(seq 1 60); do
        if curl -fsS http://127.0.0.1:9222/json/version >/dev/null 2>&1; then break; fi
        sleep 1
    done
    exec /usr/local/bin/douyin-selkies
) >/tmp/douyin-selkies.log 2>&1 &
