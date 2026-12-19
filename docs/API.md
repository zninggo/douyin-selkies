# API

Base: `http://127.0.0.1:8790`（容器内 `0.0.0.0:8790`，宿主映射默认只绑回环）。

认证：`Authorization: Bearer <DS_API_TOKEN>`。`DS_API_TOKEN` 为空时不校验（只建议本地开发）。

错误响应：`{"error": "<kind>", "message": "<text>"}`

| HTTP | kind | 含义 |
|---|---|---|
| 400 | `bad_request` | 参数缺失/JSON 不合法 |
| 401 | `unauthorized` | token 不对 |
| 502 | `upstream` / `write_failed` | 抖音返回错误或页面异常 |
| 503 | `write_failed` | 写熔断器打开 |

## 健康 / 熔断

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/health` | `{"signedIn": bool, "breaker": {"open", "reason", "until"}}` |
| GET | `/v1/gate/status` | `{"open", "reason", "until"}` |
| POST | `/v1/gate/reset` | 手动解除熔断，`{"ok": true}` |

## 读

| 方法 | 路径 | 参数 | 返回 |
|---|---|---|---|
| GET | `/v1/douyin/feed` | — | `{"items": [videoSummary]}` |
| GET | `/v1/douyin/video` | `id` | `videoSummary` |
| GET | `/v1/douyin/profile` | `sec_uid` | `dy.User` |
| GET | `/v1/douyin/self` | — | `dy.User` |
| GET | `/v1/douyin/comments` | `id` | `{"items": [commentSummary]}`（第一页） |

`videoSummary`：

```json
{"id":"","desc":"","author":"","author_id":"","duration":"","likes":0,"comments":0,"collects":0,"shares":0,"play_url":""}
```

`commentSummary`：

```json
{"id":"","text":"","author":"","author_id":"","likes":0,"replies":0}
```

## 写

全部经过 `internal/gate`：串行、最小间隔 + 随机抖动、小时/日配额，出错按风控信号熔断。

| 方法 | 路径 | Body | 说明 |
|---|---|---|---|
| POST | `/v1/douyin/like` | `{"id":"<aweme_id>","on":true}` | 点赞 / 取消 |
| POST | `/v1/douyin/favorite` | `{"id":"<aweme_id>","aweme_type":0,"on":true}` | 收藏 / 取消（图文 `aweme_type` 为 68 等，取 `videoSummary` 没有该字段，需从详情/约定取） |
| POST | `/v1/douyin/follow` | `{"uid":"<author_id>","on":true}` | 关注 / 取消，返回 `follow_status` |
| POST | `/v1/douyin/watch-later` | `{"id":"<aweme_id>","on":true}` | 稍后再看 |
| POST | `/v1/douyin/comment-like` | `{"video_id":"","cid":"","reply":false,"on":true}` | 评论/回复点赞 |
| POST | `/v1/douyin/comment` | `{"video_id":"","text":""}` | 发评论，返回 `{"id","text"}` |

成功写返回 `{"ok": true}`（`follow` 为 `{"follow_status": N}`，`comment` 为 `{"id","text"}`）。

## 会话 / 浏览器

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/douyin/login/open` | 让页面打开抖音登录页；扫码/验证在 Selkies 桌面里做 |
| POST | `/v1/douyin/session/sync` | 把页面 cookie 落盘并重载客户端；`{"ok":true,"signedIn":bool}` |
| POST | `/v1/douyin/guard/refresh` | 从页面 localStorage 刷新 ticket-guard 素材 |

## 限流默认值

见 [RISK-CONTROLS.md](RISK-CONTROLS.md)。环境变量：`DS_WRITE_MIN_INTERVAL`、`DS_WRITE_JITTER`、`DS_WRITE_PER_HOUR`、`DS_WRITE_PER_DAY`、`DS_READ_MIN_INTERVAL`、`DS_READ_PER_MINUTE`、`DS_BREAKER_COOLDOWN`。

## 示意

```bash
TOKEN=$DS_API_TOKEN
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8790/v1/douyin/feed
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"id":"7xxxxxxxx","on":true}' http://127.0.0.1:8790/v1/douyin/like
```
