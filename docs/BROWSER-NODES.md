# V0.4 浏览器节点与远程查看

开发顺序：1. 独立节点身份、心跳与容量；2. PostgreSQL 持久化与最小权限；3. 租户 profile 分配与独占运行；4. Linux Chromium/Xvfb 沙箱；5. 认证 noVNC 只读及独占人工控制；6. 多窗口、重连、故障恢复及双租户综合验收。

首批 1a 仅领域模型，心跳 30 秒失效，容量 1–256（协议上限而非实测性能），拒绝重复序号和错误代际，排空由可信控制面管理。后续必须独立认证、原子容量预留，不可将心跳自报当作可信租户授权。禁止公网直露 VNC/CDP，不保存聊天正文、键盘输入或录屏，不使用 OpenAI API；发送和登录由本人确认。CI 仅本地 mock，真实登录须本人验收。


### 配额运维（实验）
独立 `browser-quota set TENANT_UUID LIMIT OPERATION_UUID`，通过 `BROWSEAI_BROWSER_QUOTA_DSN` 配置专用 quota operator 的 verify-full PostgreSQL DSN；stdin 输入完全匹配的 `APPROVE set TENANT_UUID LIMIT OPERATION_UUID`。限额 0–256；无默认额度；下调不释放现有持久化预留。操作失败先核对审计，勿盲目重试。禁止将 DSN 或凭据写入日志。尚无浏览器启动或自动释放入口。


### 未启动预留人工释放（实验）
`browser-release unstarted RESERVATION_UUID NODE_UUID GENERATION OPERATION_UUID EVIDENCE_SHA256` 仅供独立 reconciler 运维角色使用，要求 `BROWSEAI_BROWSER_RECONCILER_DSN` verify-full 和 stdin 完整 `APPROVE` 加上述参数（不含命令名）。先排空并独立确认从未授权启动、当前代际新鲜心跳及零占用；证据摘要仅绑定人工检查，不是进程停止证明。故障、旧代际、吊销节点继续保留预留，失败先核对审计。未来启用实际浏览器前必须封闭此入口或加入可靠启动状态门禁及真实停止 fencing。


### Linux 本地 Profile 目录（实验）
仅接受可信 0700 根目录与规范 UUID 租户/Profile 标识，通过目录描述符逐级 no-follow 打开；租户和 Profile 子目录均要求当前 UID、0700。持久锁文件 0600、单硬链接、非符号链接，通过非阻塞 flock 保证同一路径本地独占。禁止运行期间删除锁 inode。该原语尚未连接控制面 claim 或启动 Chromium；同 UID 进程仍有访问能力，需后续容器/独立 UID、加密存储及可信停止证明。非 Linux 尚未支持本地运行。


### 2026-12-06 双桌面验收与剩余门禁
证据提交 `841a4cad7e0bbffe2462b27bc1801850192eef33`；[Push 47662880603](https://github.com/trade3403/browseai/actions/runs/47662880603)、[PR 47662885289](https://github.com/trade3403/browseai/actions/runs/47662885289) 各 10/10 通过，功能 E2E 各 14 项通过。真实双 UID、双租户 Chromium/Xvfb、跨 Xauthority 拒绝、独立 cgroup 回收及另一实例继续显示均通过。真实运行仍限合成空 profile 与隔离 CI，不代表生产登录或真实任务调度。
本批补只读画面手动刷新（旧连接关闭后重新授权）、全屏和独立第二只读分屏；两个 pane 均使用固定同源服务端预绑定入口，不支持由客户端挑选任意租户/profile。尚待当前提交 CI；可信运行时注册表、真实授权入口/持久 profile 与生产环境验收仍不得声称完成。禁止真实账号进入 CI；不启用自动发送。
