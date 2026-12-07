# V0.5 指令队列、人工确认与并发调度

## V0.4 开发验收基线

PR #4，证据 SHA `ca882d2cc97732513e6dc09b3879a33645ca51d5`。
Push [47664674905](https://github.com/trade3403/browseai/actions/runs/47664674905) 与 PR [47664679827](https://github.com/trade3403/browseai/actions/runs/47664679827) 均 10/10；Playwright 各 14 项，后端组合覆盖率 77.3%。真实双 Chromium/Xvfb 实例、双 UID 隔离、VNC 输入、撤销后状态清理、独立回收、只读刷新/分屏/全屏均通过各自开发测试。noVNC 的浏览器测试使用合成 RFB peer；真实桌面测试使用隔离空 profile。生产运行时注册表、真实持久 profile、授权入口、真实账号登录与生产部署仍未完成，不得据此宣布上线。PR #4 未合并。

## V0.5 开发计划

1. 纯调度候选选择与容量/分支约束（本批）。
2. 事务级调度槽和租约预留、重入/重复事件去重。
3. 指令持久化、精确内容摘要绑定、人工确认、发送结果未知保护。
4. 暂停、停止、重新授权恢复与独占人工接管联动。
5. 并发、重复事件、故障恢复、真实 PostgreSQL 与本地 mock 综合验收。

本批只选择候选：全局默认最多三个活跃项目，按优先级、入队时间、任务 UUID 排序，等待 CI 释放执行槽但不释放分支与项目保护；停止、暂停或失联时仍存在的租约不得被视为已释放。候选只来自完整可信快照，不接收 HTTP 请求；不写数据库、不获取租约、不执行浏览器动作、不派发网页指令。后续事务协调器须在锁内重新校验当前任务 revision、分支、权限、容量、租约及依赖。当前优先级/入队时间为内部候选输入，尚未接入持久化配置。真实登录与发送仍由本人操作，不使用 OpenAI API 或无人值守交互。

本批代码待 CI 验证。V0.5 使用独立分支，基于尚未合并的 V0.4 验收提交，不修改主分支。

## 第2阶段第一批：持久化原子预留
第1阶段证据 SHA `2d08e58cfbdde85bd688c41b666c1cbd67294a2a`，[Push 47668240296](https://github.com/trade3403/browseai/actions/runs/47668240296)、[PR 47668244279](https://github.com/trade3403/browseai/actions/runs/47668244279) 均 10/10，组合覆盖率 77.4%。
0046 迁移新增独立 browseai_scheduler 角色、最多三个持久槽、全局事务锁和原子 branch lease；校验当前 QUEUED/revision、启用的审计绑定及项目分支。重复调用拒绝，不刷新旧租约；不改变任务状态，不授权发送。真实 PostgreSQL 六路竞争、角色权限、重复调用、跨租户同分支和回滚重建纳入 CI。当前未接入 Go 调度器，旧入口尚未统一容量门禁；CI 等待释放槽、已预留任务恢复、可信清理及后续事务状态推进待实现。迁移回滚禁止丢弃非空槽。生产需独立登录角色、verify-full 及最小权限连接池，尚不启用。

## 第2阶段第二批：WAIT_CI 释放执行槽
0046 证据 SHA `d8f5e75ed5635dbf4ff06d6ba735fb37001f1c92`，[Push 47670181409](https://github.com/trade3403/browseai/actions/runs/47670181409)、[PR 47670186322](https://github.com/trade3403/browseai/actions/runs/47670186322) 各 10/10；真实六路 PostgreSQL 竞争标记 SCHEDULER_ATOMIC_CAPACITY_BRANCH_REPLAY_PASS 两轮均出现，组合覆盖率 77.4%。
0047 仅允许独立 scheduler 角色在相同全局事务锁内根据已持久化 WAIT_CI、准确 revision/SHA、匹配 fence 和 observe_commit 审计事件释放执行槽，写入不可由运行角色修改的历史记录；不续期或删除分支租约。错误状态、旧版本、缺审计及重复请求拒绝。回滚不允许直接丢弃历史。新增真实数据库并发释放及容量重用测试，待当前 CI 验证。未接入 Go 调度器；安全取消未启动预留、CI 后重新占槽及旧入口统一容量门禁仍待完成。不授权网页发送。

## 第2阶段第三批：未启动取消与失败重占槽
0047 证据 SHA `53f3a396bc62a60b8989f415859066f84918636c`，[Push 47672048828](https://github.com/trade3403/browseai/actions/runs/47672048828)、[PR 47672053377](https://github.com/trade3403/browseai/actions/runs/47672053377) 均 10/10；两轮真实 PostgreSQL 日志均含 SCHEDULER_WAIT_SLOT_RELEASE_FENCE_REPLAY_PASS，组合覆盖率 77.4%。
0048 只允许当前原始 QUEUED、第一阶段、无执行历史及批准的预留原子取消，删除对应槽与租约并递增任务 revision，保留取消记录，避免旧请求重开。CI_FAILED 重新占槽要求历史 WAIT_CI 释放记录、精确失败证据、未消耗修复预算、有效原 fence 和当前绑定；不续期、不消费失败、不批准修复、不改变状态。并发重复、满容量、过期 fence、旧 revision 与跨租户测试纳入真实数据库 CI。测试中的 owner 延长租约仅模拟已有效的原租约，不是生产恢复机制。尚待本批 CI。成功 CI 后下一阶段重占槽、实际 Go 接入、旧入口容量门禁及不确定运行的可信回收仍未完成。

## 第2阶段第四批：验收成功后的下一阶段重新占槽
0048 证据 SHA `eb90d58b3215e637b2e4d4b75b73683328af7e4c`，[Push 47673862363](https://github.com/trade3403/browseai/actions/runs/47673862363)、[PR 47673866170](https://github.com/trade3403/browseai/actions/runs/47673866170) 各 10/10，组合覆盖率 77.4%，取消/失败重占槽实际数据库测试通过。
0049 要求原 WAIT_CI 释放记录、已消费的 push/PR 验收证据、当前 next_stage 人工决策、精确任务 revision/阶段/原 fence、有效租约及当前 GitHub 绑定；只重新预留执行槽，不续期、不变更任务状态或发送。新增真实 PostgreSQL 并发重占槽、满容量、过期、错误 revision/decision/tenant、绑定禁用测试；owner 合成证据用于实际 SQL 事务测试，非真实 GitHub 签名验收。当前仍未接入 Go 运行调度器或统一旧入口容量门禁；不启用生产发送。待 CI 验证。

## 第2阶段第五批：Go 调度持久化适配器
0049 证据 SHA `4a25114e9ea6a5338203c3303a2d06479a12fa11`，[Push 47675688576](https://github.com/trade3403/browseai/actions/runs/47675688576)、[PR 47675692638](https://github.com/trade3403/browseai/actions/runs/47675692638) 均 10/10，实际数据库日志确认 SCHEDULER_ACCEPTED_NEXT_STAGE_REACQUIRE_PASS，组合覆盖率 77.4%。
本批 Go 内部适配器封装五个已验收 SQL 操作，同一事务检查独立 scheduler 登录身份、角色权限及五个函数执行权限，禁止额外表/函数权限；五秒截止，参数绑定，不记录凭据，已知拒绝与未知事务结果区分，批量预留遇未知结果停止，保留此前已确认提交的结果。真实 PostgreSQL Go 测试覆盖角色拒绝、重复竞争、容量、取消及旧 revision，接入原必需 database job。适配器未挂载 HTTP、未启动运行循环；可信快照来源、未知结果对账、旧入口统一容量门禁仍待实现。当前提交待 CI，不自动发送。

## 第2阶段第六批：可信快照与只读预留对账
证据 SHA `33329852fa74009477868d7a186cf047136e270a`，[Push 47677540722](https://github.com/trade3403/browseai/actions/runs/47677540722)、[PR 47677544658](https://github.com/trade3403/browseai/actions/runs/47677544658) 均 10/10，真实 Go/PostgreSQL 适配器测试通过，覆盖率 77.6%。
0050 新增仅 scheduler 角色可调用的有界完整任务快照与精确预留观察函数，不输出指令正文或凭证；超过 10000 行拒绝整个快照，默认中性优先级，使用创建时间。快照检查已审计绑定、阶段计划基本完整性、保留租约；不作为实时授权。对账观察 held/expired/cancelled/unknown，不续租、不重试、不授权。Go 角色白名单扩展到七个函数；真实数据库测试覆盖重启模拟、错误项目、过期租约、取消记录、缺失阶段计划。当前只读快照尚未接入运行循环，精确阶段计划与授权的事务级重新校验、旧入口统一容量门禁、完整未知结果恢复仍待完成，禁止生产自动调度和网页发送。待 CI 验证。

## 第2阶段第七批：统一容量门禁（离线切换基础）
0050 证据 SHA `64e381bede867e01c6d9dca9356b499caaab636b`，[Push 47679324236](https://github.com/trade3403/browseai/actions/runs/47679324236)、[PR 47679328441](https://github.com/trade3403/browseai/actions/runs/47679328441) 各 10/10，组合覆盖率 77.6%。
0051 默认关闭，只有数据库 owner 可在无租约、无槽、无非终态执行任务时离线开启。开启后旧租约插入入口拒绝非 scheduler 角色；进入 READY/AWAIT_APPROVAL/DEVELOPING/HANDOFF 等状态必须绑定当前任务的有效槽及 fence，新/修复准入要求精确旧 revision；暂停/停止不释放未对账资源。真实 PostgreSQL 事务测试验证忙碌切换拒绝、旧入口阻断、合法槽准入、过期拒绝、停止保留容量；测试回滚，不启用生产。门禁只约束容量，不替代人工批准、阶段计划、任务状态机及证据授权。未挂载正式调度循环，仍需事务级阶段计划校验、安全续租及终态可信回收；不自动发送。待当前 CI。

## 第2阶段第八批：事务阶段计划与实时绑定门禁
0051 修复证据 SHA `631648c2b6cd31fa24ae48f25ca56d901103ebe1`，[Push 47682820414](https://github.com/trade3403/browseai/actions/runs/47682820414)、[PR 47682825373](https://github.com/trade3403/browseai/actions/runs/47682825373) 各 10/10，实际 SCHEDULER_UNIFIED_GATE_CUTOVER_PASS，覆盖率 77.5%–77.6%。
0052 在统一门禁开启时对新租约及进入执行状态进行事务内阶段结构/依赖/验收检查，锁定实时 GitHub 绑定和租户；同一任务锁序列化阶段编辑，任何保留租约（包括过期）阻止修改阶段内容、删除或改变阶段数。门禁关闭保持旧模式；测试覆盖非法验收重复、无残留租约、保留期间修改、绑定禁用后的拒绝及原安全测试，待 CI。SQL 空白判断使用 PostgreSQL 字符分类，完整 Go 计划校验仍保留；该门禁不代替人工批准或签名证据。安全续租、终态可信回收、正式运行循环尚未接入，生产门禁默认关闭。

## 第2阶段第九批：安全续租 CAS
0052 证据 SHA `408bf0157cea9711c7dc39cf52d1733845ae1d69`，[Push 47684841716](https://github.com/trade3403/browseai/actions/runs/47684841716)、[PR 47684846396](https://github.com/trade3403/browseai/actions/runs/47684846396) 各 10/10，SCHEDULER_TRANSACTION_PLAN_BINDING_PASS 实际出现，覆盖率 77.5%。
0053 门禁开启时只允许独立 scheduler 角色按当前 task revision、fence、原 expires_at 进行续租 CAS；数据库时钟确认原期限仍有效且不足30秒，延长至当前时间后60秒，不积累期限；校验阶段计划、实时审计绑定以及执行槽或对应 WAIT_CI 释放记录。暂停、失联、终态拒绝；旧入口不得延长期限或改写身份，迁移 owner 仅允许缩短期限。Go 适配器白名单增加第八个函数，未知结果仍禁止盲目重试。CI 新增真实数据库门禁下有效续租、旧 revision、重复 CAS、过期拒绝测试。等待 CI 无槽续租路径、并发续租真实竞争、续租可信快照来源和正式循环仍需后续验收；终态资源回收待实现，门禁默认关闭，不自动发送。

## 第2阶段第十批：终态离线对账回收
0053 证据 SHA `628140d4040471c00d49bd414b3346fbdb8e7392`，[Push 47686696159](https://github.com/trade3403/browseai/actions/runs/47686696159)、[PR 47686700295](https://github.com/trade3403/browseai/actions/runs/47686700295) 各 10/10，实际 SCHEDULER_RENEWAL_CAS_EXPIRY_PASS，覆盖率 77.5%。
0054 门禁开启时禁止旧应用直接删除分支租约，包括 WAIT_CI 已释放执行槽的租约。仅数据库 owner 可在离线人工核对并撤销外部执行权限后调用终态对账；精确 STOPPED/COMPLETED、revision、原 fence、已到期租约、原槽或 WAIT_CI 历史、一次性审批 ID 及独立核对记录摘要，原子写回收凭证并删除槽和租约。不接受单纯到期作为外部执行已停止的证据，SQL 不验证实际远程清理，测试使用合成核对摘要。拒绝普通运行角色、旧版本、错误 fence、缺摘要和重复调用，验证同分支新 fence。尚待 CI；无槽终态回收、并发续租和可信运行循环仍需综合验收，正式对账入口未挂载，门禁默认关闭。无自动发送。

## 第2阶段第十一批：开启门禁的真实并发生命周期验收
0054 证据 SHA `9d73511d77478be12935ee4fd2150363c585fee9`，[Push 47688460362](https://github.com/trade3403/browseai/actions/runs/47688460362)、[PR 47688465014](https://github.com/trade3403/browseai/actions/runs/47688465014) 均 10/10，实际 SCHEDULER_TERMINAL_RECONCILIATION_PASS，覆盖率 77.5%。
新增独立 CI 测试库克隆，开启门禁后验证 WAIT_CI 释放槽但保留分支、八连接对同一到期时间 CAS 续租唯一成功、禁用绑定/旧 revision 拒绝、无槽终态仍阻断旧释放入口、四连接终态对账唯一成功、原 fence 不影响后继 fence。合成状态/审计/离线核对摘要只测试数据库事务，非真实外部执行清理。未改变生产默认门禁；待 CI 验证。下一增量为可信续租输入和有限调度运行循环，不接入自动发送。

## 第2阶段第十二批：有界原子调度循环
证据 SHA `d1c3e20abf133b28ca6edb0c630abc7701a1db92`，[Push 47690367045](https://github.com/trade3403/browseai/actions/runs/47690367045)、[PR 47690373600](https://github.com/trade3403/browseai/actions/runs/47690373600) 各 10/10，两个真实并发验收标记均出现，覆盖率 77.5%。
0055 仅门禁开启及独立 scheduler 角色下，事务持有容量串行锁，读取至多32条待续租的已释放 CI 等待记录（超限拒绝整个周期），同一五秒事务读完整快照、重新核对并续租、按规划预留至多3槽，任何异常回滚或报告未知提交；不自动释放 WAIT_CI 槽、不为活动浏览器盲目续租、不自动重试。内部循环取消或首错退出，间隔1–10秒。复用隔离 CI 克隆验证真实 Go 周期、容量、重复周期、门禁关闭拒绝，原有验收不减。当前仅内部循环，尚无生产启动/运行凭证接线；等待下一阶段指令和人工授权接口。待本轮 CI。
