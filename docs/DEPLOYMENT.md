# 部署与运维

## 组成

- **Selkies 桌面**：来自 `ghcr.io/selkies-project/selkies/base:main-ubuntu26.04`，提供 X 显示与浏览器串流（3000 HTTP / 3001 HTTPS）。
- **Chrome**：`google-chrome-stable`，由 `root/scripts/start.sh` 在桌面 autostart 时拉起，CDP 监听 `127.0.0.1:9222`，profile 在 `/config/chrome-profile`。
- **API**：`douyin-selkies`，监听 `0.0.0.0:8790`（compose 映射到宿主 `127.0.0.1:8790`）。

## 卷

`/config`：

| 路径 | 内容 |
|---|---|
| `/config/douyin/cookies.json` | 账号 cookie（`sessionid` 等） |
| `/config/douyin/device.json` | 设备 cookie（`ttwid`、`UIFID_TEMP`…） |
| `/config/douyin/guard.json` | ticket-guard 素材 |
| `/config/douyin/accounts/` | 账号/登录存档 |
| `/config/chrome-profile/` | Chrome profile（cookie、localStorage） |

**整个 `/config` 就是设备与账号身份**：备份即备份它，泄露即泄露登录态。不要提交到 git，不要分享。

## 首次启动

1. `cp .env.example .env`，设置 `PASSWORD` 与 `DS_API_TOKEN`。
2. `docker compose up -d --build`。
3. 看日志：`docker compose logs -f`（Chrome 日志 `/tmp/chrome.log`，API 日志 `/tmp/douyin-selkies.log`）。
4. 打开 `https://localhost:3001`，在 Chrome 窗口里登录 / 过验证。
5. `curl -X POST -H "Authorization: Bearer $DS_API_TOKEN" http://127.0.0.1:8790/v1/douyin/session/sync`，确认 `/health` 的 `signedIn: true`。

## 硬件

- `/dev/dri` 可选（给桌面/Chrome 硬件加速）。
- `shm_size` 建议 ≥1GB。
- 出口 IP 尽量固定、家宽优先（机房 IP 写操作风险高）。

## 已知未验证

- Docker 镜像未实际构建验证；Chrome 启动与 Selkies 桌面/`/etc/container-entrypoint.sh` 的配合需在容器里实测。
- API 的 `DS_LISTEN` 默认 `0.0.0.0:8790`，依赖 compose 的 `127.0.0.1:8790:8790` 限制宿主暴露；直接 `docker run -p 8790:8790` 会暴露到公网，务必带 token。

## 升级 / 排障

- 页面掉登录：在 Selkies 桌面重新登录，再 `session/sync`。
- 写返回 503：熔断打开，先到桌面看是否需要验证，处理完 `gate/reset`。
- 写返回 502：看 `/tmp/douyin-selkies.log` 与 API 的 `message`。
- 改限流：改 `.env` 的 `DS_*` 后 `docker compose up -d`。

## 安全

- 不要把 3456/8790 直接暴露公网；API 是签名/会话能力的入口。
- 用强口令：`PASSWORD`（Selkies）与 `DS_API_TOKEN`。
- 日志里不要打印 cookie。
