# Contributing

## 开发环境

- Go 1.27+（`go.mod` 要求，`GOTOOLCHAIN=auto` 会自动取）。
- Docker（仅构建镜像/端到端时）。

```bash
go build ./...
go vet ./...
go test ./...
gofmt -l .        # 应为空
```

## 约定

- **只动必要的地方**：改动要能追溯到问题/需求。
- **新增行为要带测试**：`internal/gate`、`internal/api` 用假后端即可；签名改动用 `internal/sign` 的 golden 对拍。
- **不要改 `internal/dy` 的上游语义**，除非明确要修 bug，并在 PR 里说明；否则优先同步上游。
- **不要提交任何凭据**：`config/`、`data/`、`cookies.json`、`device.json`、`guard.json`、Chrome profile、`.env`、v2ray/代理文件都不要进仓库。见 [SECURITY.md](SECURITY.md)。
- **文档与代码同步**：改 API 更新 `docs/API.md`；改限流更新 `docs/RISK-CONTROLS.md`；改移植范围更新 `docs/UPSTREAM.md`。
- 提交信息用祈使句说明改了什么，例如：`fix: write breaker trips on verification error`。

## 提交前

```bash
gofmt -w .
go vet ./...
go test ./...
git grep -nI -E '(sessionid|sid_tt|ttwid|UIFID_TEMP|msToken)=[A-Za-z0-9]' -- ':!*.go' || true
```
