# 开源抖音项目防风控实践整理

本文整理自 `rebrowser-patches`、`Patchright`、`MediaCrawler`、`Douyin_TikTok_Download_API` 与 `MyDouyin` 的公开实践，并对照当前项目的现状。

> 提醒：没有任何方案能保证不封号。防风控的核心是**像真实用户的环境 + 像真实用户的行为节奏**，而不是靠 JS Hook 硬改指纹。

## 1. 市面主流防风控要点

| 维度 | 社区主流做法 | 来源 | 当前项目状态 |
|---|---|---|---|
| **浏览器形态** | 用真实有头 Google Chrome，不用 `--headless` 和 `--enable-automation`，避免 `navigator.webdriver=true` | `MediaCrawler` / `MyDouyin` | ✅ 已做到（实测 `webdriver: false`） |
| **CDP `Runtime.enable` 泄漏** | 标准 Playwright/Puppeteer 会常开 `Runtime.enable`，页面可通过 `console`/原型 getter 间接察觉调试器存在。修复方式是**不启用全局 `Runtime.enable`**（或用 `rebrowser-patches` / `Patchright`） | `rebrowser-patches` / `Patchright` | ✅ 本次已移除 `Page.enable` / `Runtime.enable` / `Network.enable` 常驻开启 |
| **写操作签名** | 不自己拿 Cookie 直发写接口，必须经过官方前端 SDK（`bdms` / `ucSecureConsumerSDK` / `DTraitSDK`）及 `bd-ticket-guard` | `MyDouyin` | ✅ 已做到 |
| **浏览器环境一致性** | Go 侧/脚本侧请求的 UA、`Sec-Ch-Ua*`、`Accept-Language`、屏幕参数、签名 `browserInfo` 与真实浏览器会话保持一致 | `MyDouyin` / 通用反爬实践 | ✅ 已做到（实测 `consistent: true, issues: null`） |
| **硬件 GPU / WebGL** | 容器挂载 `/dev/dri` 并保证进程具备 `video`/`render` 组权限，避免退回 SwiftShader 软渲染特征 | 容器化浏览器通用实践 | ✅ 已做到（实测 `Mesa Intel UHD Graphics 620`） |
| **指纹伪造风险** | 不建议用 JS Hook 强行篡改 `WebGL` / `Canvas` / `navigator` 返回值，容易被原型链/`toString` 检查识别 | 通用反作弊分析 | ✅ 仅做只读探针与告警，不做篡改 |
| **IP 与频率** | 尽量使用干净住宅出口 IP（避免刚封过号的 IP）；读写严格串行 + 随机抖动 + 小时/日配额；状态持久化不因重启清零；遇验证/403/429/登出立即熔断且不自动重试写 | `MediaCrawler` / `Douyin_TikTok_Download_API` | ✅ `internal/gate` 读写串行+抖动+落盘持久化+读异常联动熔断，写 `tries=1` 不重试 |
| **读请求 TLS / HTTP2 指纹** | Go `net/http` 或普通 Python HTTP 库的 TLS/HTTP2 指纹不同于 Chrome；最稳的是低频读请求也通过真实浏览器页面 `fetch` 发起 | 通用反爬实践 | ✅ 已默认开启 `DS_READ_VIA_BROWSER=true`（Web/IM 读统一走 Chrome 页面 `fetch`） |
| **高危原生 Hook / Webpack 注入接口** | 避免在页面 Hook `fetch`/`XMLHttpRequest.prototype` 或注入 `webpackChunk` | `MyDouyin` 实测教训 | ✅ `/v1/douyin/im/send` 与 `/v1/douyin/im/share` 默认禁用（需显式 `DS_ALLOW_HIGH_RISK_IM=true`） |
| **页面交互真实性** | 避免 `document.dispatchEvent(new MouseEvent(...))`（`isTrusted: false`）与全局标志污染 | 反自动化实践 | ✅ 已改为 CDP `Input.dispatchMouseEvent`（`isTrusted: true`） |
| **显示器分辨率与持久化盘** | 避免 Xvfb 默认古董 `1280x1024` 与挂载在 `tmpfs` 内存盘 | 容器化运维实践 | ✅ 启动脚本自动新增并切换 `1920x1080@60Hz`，且对 `/config` 落在 `tmpfs` 发出告警 |
| **Cookie / 会话持久化** | 持久化完整 Chrome Profile，避免频繁重新扫码或跨容器重建丢失设备绑定与 `Singleton*` 锁死 | `MediaCrawler` / `MyDouyin` | ✅ 已持久化 `./config` 并自动清理 `Singleton*` |
| **浏览器版本稳定性** | 固定基础镜像 digest 与 Chrome 版本，避免无意重建导致 UA / Client Hints / TLS 指纹大版本跳变 | 容器化运维实践 | ✅ 基础镜像已锁 digest；Chrome 支持 `--build-arg CHROME_DEB_URL=...` 固定 |

## 2. 本次降低 CDP 暴露面的改动

在 `internal/browser/web.go` 中移除了连接时默认调用的 `Page.enable`、`Runtime.enable`、`Network.enable`：

- `Runtime.evaluate`、`Page.navigate`、`Network.getAllCookies` 均无需开启上述事件域即可直接调用。
- 避免 `Runtime.enable` 在页面内留下的全局调试器副作用。

## 3. 账号安全操作原则

1. **刚封过小号的出口 IP 短期不要登新号**，优先隔一段时间或更换干净出口。
2. **新登录先人工在 noVNC 桌面里正常使用几天**，不要刚扫码就调用任何写 API。
3. **写操作（尤其私信、关注、评论）保持最保守配额**，遇到验证码/异常立即停止并人工处理。
