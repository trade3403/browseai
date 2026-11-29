# V0.4 浏览器节点与远程查看

开发顺序：1. 独立节点身份、心跳与容量；2. PostgreSQL 持久化与最小权限；3. 租户 profile 分配与独占运行；4. Linux Chromium/Xvfb 沙箱；5. 认证 noVNC 只读及独占人工控制；6. 多窗口、重连、故障恢复及双租户综合验收。

首批 1a 仅领域模型，心跳 30 秒失效，容量 1–256（协议上限而非实测性能），拒绝重复序号和错误代际，排空由可信控制面管理。后续必须独立认证、原子容量预留，不可将心跳自报当作可信租户授权。禁止公网直露 VNC/CDP，不保存聊天正文、键盘输入或录屏，不使用 OpenAI API；发送和登录由本人确认。CI 仅本地 mock，真实登录须本人验收。


### 配额运维（实验）
独立 `browser-quota set TENANT_UUID LIMIT OPERATION_UUID`，通过 `BROWSEAI_BROWSER_QUOTA_DSN` 配置专用 quota operator 的 verify-full PostgreSQL DSN；stdin 输入完全匹配的 `APPROVE set TENANT_UUID LIMIT OPERATION_UUID`。限额 0–256；无默认额度；下调不释放现有持久化预留。操作失败先核对审计，勿盲目重试。禁止将 DSN 或凭据写入日志。尚无浏览器启动或自动释放入口。
