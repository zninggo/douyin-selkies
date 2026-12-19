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
| POST | `/v1/douyin/session/sync` | 把页面 cookie 落盘并重载客户端，同时刷新浏览器档案；返回 `{"ok":true,"signedIn":bool,"consistent":bool,"software_renderer":bool,"identity_issues":[...]}` |
| POST | `/v1/douyin/guard/refresh` | 从页面 localStorage 刷新 ticket-guard 素材 |
| GET | `/v1/douyin/identity` | 返回当前实采浏览器档案、一致性校验问题与软渲染（SwiftShader 等）标记 |

## 收藏 / 播放列表 / 个人内容

| 方法 | 路径 | 参数 / Body | 说明 |
|---|---|---|---|
| GET | `/v1/douyin/collected` | — | 收藏视频列表（第一页） |
| GET | `/v1/douyin/collect-folders` | — | 全部收藏夹 |
| POST | `/v1/douyin/collect-folders` | `{"name":"","public":false}` | 新建收藏夹（走写限流） |
| POST | `/v1/douyin/collect-folders/move` | `{"video_id":"","folder_id":"","folder_name":"","selected":["..."]}` | 将作品加入/移动到收藏夹（走写限流） |
| GET | `/v1/douyin/mixes` | — | 收藏的合集/播放列表（第一页） |
| GET | `/v1/douyin/mix/videos` | `mix_id` | 指定合集/播放列表内视频（第一页） |
| GET | `/v1/douyin/watch-later` | — | 稍后再看列表（第一页） |
| GET | `/v1/douyin/history` | — | 观看历史（第一页） |
| GET | `/v1/douyin/liked` | `sec_uid`（可选，默认自己） | 点赞列表（第一页） |
| GET | `/v1/douyin/posts` | `sec_uid`（可选，默认自己） | 作品列表（第一页） |
| GET | `/v1/douyin/follow-feed` | — | 关注动态（第一页） |
| GET | `/v1/douyin/friend-feed` | — | 朋友动态（第一页） |
| GET | `/v1/douyin/notices` | — | 通知列表（第一页，不标记已读） |
| GET | `/v1/douyin/unread` | — | 未读通知数 |
| POST | `/v1/douyin/not-interested` | `{"id":""}` | 标记不感兴趣（走写限流） |
| POST | `/v1/douyin/recommend` | `{"id":"","on":true}` | 推荐 / 取消推荐（走写限流） |

## 私信（IM）

| 方法 | 路径 | 参数 / Body | 说明 |
|---|---|---|---|
| GET | `/v1/douyin/im/chats` | — | 会话列表与最近消息 |
| POST | `/v1/douyin/im/send` | `{"chat_id":"","text":""}` | 发送文本私信（走写限流） |
| GET | `/v1/douyin/im/share-friends` | — | 可分享好友/群聊列表 |
| POST | `/v1/douyin/im/share` | `{"video_id":"","target_id":"","dry":false}` | 分享视频给好友/群聊（走写限流） |

## 限流默认值

见 [RISK-CONTROLS.md](RISK-CONTROLS.md)。环境变量：`DS_WRITE_MIN_INTERVAL`、`DS_WRITE_JITTER`、`DS_WRITE_PER_HOUR`、`DS_WRITE_PER_DAY`、`DS_READ_MIN_INTERVAL`、`DS_READ_PER_MINUTE`、`DS_BREAKER_COOLDOWN`。

## 示意

```bash
TOKEN=$DS_API_TOKEN
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8790/v1/douyin/feed
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"id":"7xxxxxxxx","on":true}' http://127.0.0.1:8790/v1/douyin/like
```
