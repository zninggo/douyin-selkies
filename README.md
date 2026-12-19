# douyin-selkies

把抖音网页端放进轻量 Docker 容器（`Xvfb + openbox + x11vnc + noVNC`），同时提供一个带限流的 HTTP API 来读写当前登录的账号。适合把账号放在 NAS 或服务器上长期挂着，让程序或 AI Agent 调接口操作，需要扫码或过验证码时再打开 noVNC 画面手动处理。

[![CI](https://github.com/zninggo/douyin-selkies/actions/workflows/ci.yml/badge.svg)](https://github.com/zninggo/douyin-selkies/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

容器里 Chrome 打开 douyin.com，登录、验证码、写操作签名都在页面里完成。Go 进程通过 CDP 驱动这个页面，对外提供一个只做读写的 HTTP API，读写都要过限流，遇到验证/登出就熔断写操作。

```
浏览器 ── Selkies ──> Xvfb + Openbox
                        └─ Chrome ── CDP 9222 ── douyin-selkies API (:8790)
                                                     └─ internal/dy ──> 抖音 Web API
```

写操作为什么不能直接发：抖音的写接口要页面里的官方 SDK 签名，自己拿 cookie 发会被判未登录并踢掉整端会话（见 `internal/dy/write.go`）。

## 跑起来

```bash
cp .env.example .env    # 设 PASSWORD 和 DS_API_TOKEN
docker compose up -d --build
```

打开 `http://localhost:6080/vnc.html`，在 noVNC 桌面的 Chrome 里登录抖音，然后：

```bash
curl -X POST -H "Authorization: Bearer $DS_API_TOKEN" http://127.0.0.1:8790/v1/douyin/session/sync
curl -H "Authorization: Bearer $DS_API_TOKEN" http://127.0.0.1:8790/v1/douyin/feed
```

端口 `6080` 是 noVNC 桌面，`8790` 是 API（宿主默认只绑 `127.0.0.1`）。防风控实践整理见 [docs/ANTI-RISK-NOTES.md](docs/ANTI-RISK-NOTES.md)。

## 接口

除 `/health` 外都要 `Authorization: Bearer <DS_API_TOKEN>`。

| 方法 | 路径 |
|---|---|
| GET | `/health`、`/v1/gate/status` |
| POST | `/v1/gate/reset` |
| GET | `/v1/douyin/feed`、`/video?id=`、`/profile?sec_uid=`、`/self`、`/comments?id=` |
| POST | `/v1/douyin/like`、`/favorite`、`/follow`、`/watch-later`、`/comment-like`、`/comment` |
| POST | `/v1/douyin/login/open`、`/session/sync`、`/guard/refresh` |

字段和请求体见 [docs/API.md](docs/API.md)。

## 配置

| 变量 | 默认 | 说明 |
|---|---|---|
| `PASSWORD` | — | Selkies 口令 |
| `DS_API_TOKEN` | 空 | API token，空则不校验 |
| `DS_DATA_DIR` | `/config/douyin` | 登录态/设备身份目录 |
| `DS_LISTEN` | `0.0.0.0:8790` | API 监听地址 |
| `DS_CDP_URL` | `http://127.0.0.1:9222` | Chrome DevTools |
| `DS_WRITE_MIN_INTERVAL` | `3m` | 写最小间隔 |
| `DS_WRITE_JITTER` | `10m` | 写随机抖动 0–10m |
| `DS_WRITE_PER_HOUR` | `4` | 每小时写上限 |
| `DS_WRITE_PER_DAY` | `30` | 每日写上限 |
| `DS_READ_MIN_INTERVAL` | `1200ms` | 读最小间隔 |
| `DS_READ_PER_MINUTE` | `40` | 每分钟读上限 |
| `DS_BREAKER_COOLDOWN` | `30m` | 熔断冷却 |

限流细节和依据见 [docs/RISK-CONTROLS.md](docs/RISK-CONTROLS.md)，部署见 [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)。

## 开发

Go 1.27+。

```bash
go build ./...
go vet ./...
go test ./...
```

目录：

- `cmd/douyin-selkies/` API 入口
- `internal/dy/` 抖音客户端
- `internal/sign/` a_bogus
- `internal/browser/` CDP 和签名页
- `internal/gate/` 限流、熔断
- `internal/api/` HTTP 接口
- `internal/adapter/` dy → api
- `root/` 容器入口和启动脚本

## 目前

- 单测和 CI 是绿的；Docker 镜像、容器里 Chrome、真号登录和写操作都还没实跑过。
- 只接了内容读写，`internal/dy` 里的 IM、直播、弹幕没接 API。
- 限流只能降低风控概率，不是保险。先用小号。
- `/config` 里是登录态，别提交别外传，见 [SECURITY.md](SECURITY.md)。

## 致谢

- [margbug01/MyDouyin](https://github.com/margbug01/MyDouyin)：`internal/dy`、`internal/sign`、`internal/atomicfile`、`internal/media/{frames,loudness}.go` 与签名页 HTML
- [selkies-project/selkies](https://github.com/selkies-project/selkies)：桌面镜像与 WebRTC 串流
- [nickrunning/wechat-selkies](https://github.com/nickrunning/wechat-selkies)：容器结构与 Selkies 集成方式

## License

Apache-2.0。归属声明见 [NOTICE-UPSTREAM-MyDouyin](NOTICE-UPSTREAM-MyDouyin)，移植清单见 [docs/UPSTREAM.md](docs/UPSTREAM.md)。
