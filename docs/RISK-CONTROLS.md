# 风险控制：限流与熔断

原则：请求必须像「一个人手动、低频」的操作，而不是脚本批量。限额只能降低触发概率，不能保证不被风控。

## 默认参数（`internal/gate.DefaultLimits`）

| 项 | 默认 | 说明 |
|---|---|---|
| `WriteMinInterval` | 3m | 两次写之间的最小间隔 |
| `WriteJitter` | 10m | 在其上叠加 0–10m 随机抖动 |
| `WritePerHour` | 4 | 每小时写上限 |
| `WritePerDay` | 30 | 每日写上限 |
| `ReadMinInterval` | 1200ms | 两次读之间最小间隔 |
| `ReadPerMinute` | 40 | 每分钟读上限 |
| `BreakerCooldown` | 30m | 熔断打开时长 |

写操作由 `Gate.write` 互斥锁串行；配额超限直接返回错误，不排队。

## 熔断信号

`Gate.DoWrite` 的 `fn` 返回错误且 `IsRiskSignal(err)` 为真时 `Trip`：

- 错误文本包含：`验证`、`未登录`、`KICK`、`吊销`、`517`、`风控`、`limit`、`too many`、`安全`。
- 熔断期间所有写返回 `ErrBreakerOpen`（HTTP 503）；读不受影响。
- 冷却结束自动恢复；或人工 `POST /v1/gate/reset`。
- 熔断只记录最近一次原因（`/health`、`/v1/gate/status` 可查）。

注意：这是**基于错误文本的启发式**，不是抖音官方风控码的映射。后续可改为按 `dy` 返回的具体状态码/结构判断。

## 参数依据（抖音 Web API 的实测观察）

- 抖音限流常表现为 `HTTP 200` + 0 字节响应体，不是 4xx：并发 3 连发 14 次 → 11 次空体；隔 45s 单发成功；隔 3s 连发 3 次成功。→ 批量必须串行 + 间隔 ≥1s，空体等 1.5s 重试一次。
- 机房 ASN 上写 `message/send` 会返回 `{"decision":"KICK"}` 并吊销会话；登录层、读层只是加验。→ 优先家宽/固定出口，写更要保守。
- 出口 IP 变化要重新匿名引导 `ttwid`/`UIFID_TEMP`（`internal/dy` 的 `ensureAnonymous` 有实现）。

## 不做什么

- 不并发写；不自动重试写（评论/点赞重试可能重复发）。
- 不在熔断期间硬闯；不绕过验证码。
- 不批量注册、不撞库、不刷量。
