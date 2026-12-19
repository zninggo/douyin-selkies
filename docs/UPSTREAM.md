# 上游移植说明

本项目不是任何上游仓库的 fork。以下按文件移植，保留原许可与署名。

## margbug01/MyDouyin（Apache-2.0）

来源：<https://github.com/margbug01/MyDouyin>（提交历史在其仓库）。
完整第三方声明见根目录 [NOTICE-UPSTREAM-MyDouyin](../NOTICE-UPSTREAM-MyDouyin)（来自上游 `NOTICE`，包含上游自身的第三方组件声明）。

| 本仓库路径 | 上游路径 | 改动 |
|---|---|---|
| `internal/dy/` | `internal/dy/` | import 路径由 `douyin/internal/...` 改为 `github.com/zninggo/douyin-selkies/internal/...`；仅拷贝非测试文件 |
| `internal/sign/` | `internal/sign/` | 同上；含 `abogus_test.go` |
| `internal/atomicfile/` | `internal/atomicfile/` | 同上 |
| `internal/media/frames.go`、`loudness.go` | `internal/media/` | 同上；只为满足 `internal/dy` 的类型依赖 |
| `internal/media/hevc_other.go` | 新增 | `SupportsHEVCHardware() bool` 桩：页面由浏览器解码，Go 侧恒为 false |
| `internal/browser/signpage.go` | `internal/app/signpage.go` | package 改为 `browser`；签名页 HTML 与常量原样保留 |
| `testdata/abogus_browser.json` | `testdata/abogus_browser.json` | 原样 |

未移植：`internal/app` 的 MyGo 桌面界面、`internal/core`、`internal/webclient`、`internal/hg`、`internal/fq`、`internal/live` 等其它模式。`internal/dy` 里保留的 IM、直播、弹幕代码随包带入，但尚未对外暴露 API。

## nickrunning/wechat-selkies（MIT）

来源：<https://github.com/nickrunning/wechat-selkies>。
参考了 `Dockerfile`、`root/wechat-container-start`、`root/defaults/autostart`、`root/scripts/start.sh` 的 Selkies 容器组织方式（环境变量、PUID/PGID 处理、autostart 启动应用）。未拷贝其代码；本项目代码以本仓库许可为准。

## 其它参考（未拷贝代码）

- [selkies-project/selkies](https://github.com/selkies-project/selkies)：基础镜像与桌面机制。

## 上游同步

上游更新时，按上表路径重新拷贝同名文件、改 import 路径，跑 `go build ./...` 与 `go test ./...`。`internal/browser/signpage.go` 依赖的上游常量在 `internal/app/web.go`（`signPageCheckJS`、`fullPageCheckJS`、`pointerWarmJS`），若上游改动需同步 `internal/browser/web.go`。
