# Security

## 敏感数据

- `/config`（挂载卷）包含抖音登录 cookie、设备身份、ticket-guard 素材和 Chrome profile，**等同于账号凭据**。不要提交到 git、不要贴到 issue、不要分享。
- `.env` 中的 `PASSWORD`、`DS_API_TOKEN` 不要提交；只提交 `.env.example`。
- API 默认只绑 `127.0.0.1:8790`，`DS_API_TOKEN` 为空时不校验。对外暴露前必须设置 token 并加 TLS/反代。
- Selkies 端口同样带登录态画面，使用强 `PASSWORD`。

## 报告问题

不要在公开 issue 里贴 cookie、token、会话截图（含二维码、手机号）。只描述版本、复现步骤和不含凭据的日志片段。安全问题请通过仓库的私有报告渠道联系维护者。

## 范围说明

本项目仅用于个人账号的自动化读写，限流与熔断只是降低触发风控的概率，不保证账号安全。使用者自行承担风险。
