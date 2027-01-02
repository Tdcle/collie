# Upstream Sync Ledger (`lihuanyu0w0/collie` → `Tdcle/collie`)

> **定位原则**：`Tdcle/collie` `main` 是**原生控 Windows 宿主机 + Alpine Slate 极简 UI**的个人精品分支，与上游 `lihuanyu0w0/collie` 已深度分叉。
> **铁律**：**绝不执行 `git merge upstream/main`**。只通过周期性只读巡检（`scripts/check-upstream.sh`）按单点能力精准移植纯算法/可靠性改进，严守防膨胀红线。

---

## 1. 上游巡检基线

| 项 | 值 |
| :--- | :--- |
| **上游仓库** | `upstream` = `https://github.com/lihuanyu0w0/collie.git` |
| **自研主分支** | `origin/main` = `https://github.com/Tdcle/collie.git` (`main`) |
| **当前基线 Tag** | `v0.5.4`（标签提交 `70f5a4df`） |
| **日报巡检截止提交** | `091f1b82`（覆盖 `beb7bcb9..091f1b82`） |
| **上次巡检日期** | `2027-01-01`（北京时间，巡检 2026-12-31 窗口 `475b091f..091f1b82` 共 60 笔 DAG 提交，含已同步 `v0.5.3` 14 笔 + 纯新增 46 笔） |
| **独立上游 PR 分支（勿动）** | `fix/new-task-agent-selectors`、`fix/web-terminal-wrapped-links` |

### 2027-01-01 日报 P1-1 / P1-2 单点移植（不推进基线，仍为 `v0.5.4 @ 091f1b82`）

按 2027-01-01 上游日报筛选，单点移植 **P1-1**（消除持 `sp.mu` 的 SQLite IO 与热点只读隔离）与 **P1-2**（错误分类防误杀加固 + 手动切模型 Effort 能力夹紧）；**完整基线仍维持 `v0.5.4 @ 091f1b82`，P1-3 与 `v0.5.5` 暂未推进**。

| 批次 | 上游参考 | 自研适配与红线剥离 |
| :--- | :--- | :--- |
| **P1-1** | `b75446bb` → `2ccb126e` → `f0f2a20b`（合并 `9d6ff1c3`） | `hasTriggerKeyLocked`、`historyEntryLocked`/`historyTriggerLocked`、`wakeWait`/`wakeStatus`、`lastDream`/`loadDreamDispatchedSlot`/`loadDreamRecoveryRetries`、`routerRunLocked`、`watchEngineDB`/`probeQuiet`/`scanMissingBindings`、`resolveWorkerProjectID`/`artifactPointers`、`engineAnswer`、`superReport`/`acceptStaleTasks`、`PendingOutbox`/`reviewTask`/`spawnReplay`/`ResolveProjectBinding`/`offlineExternalSnapshot`/`loadHistory`/`loadSessionMetaLocked`/`checkQuotaAlerts`/`offline_queue` 等热点只读统一切至 `readDB()`（带 nil 防御）；`attentionLocked` 重构为 `recordAttention` 遵循 `flushMu → sp.mu` 预留序号与快照、解锁提交、回锁按 ID 有序发布，`setRouterRun`、`wakeWait`（`/api/super`）与 `tick()` 的 `ackNonActionableOutbox`/`recordWake(ignored)` 全部移出 `sp.mu`。**剥离**：不引入 `seenPanes` 异步盘写（自研 `seen.go` 纯内存）、`PeerManager`（Pals）、`ReactEntry`、`TopicReadCursors`、`approval_tokens`。 |
| **P1-2** | `208a22e2`、`f392bbbd`、`9e15b691`、`31bd20ad`、`3bec14db`、`941af165`、`b54d7545`、`657c9a9d` | `worker_error.go` 新增 `stripTimeBudgetPhrases`、`isTimeBudgetTimeoutError`，收紧 `hardBudgetOr402Pattern` RE2 ASCII `\b` 词边界（保留括号与中文匹配），新增 `workerContentBlockPattern`/`contentBlockBannerPattern` 覆盖敏感内容拒答（`InputTextSensitiveContentDetected`、`OutputTextSensitiveContentDetected`、`PROHIBITED_CONTENT`、`output blocked by content filtering policy` 等）；联动 `super_router.go`（`routerPermanentErrRe`、拒答止损不重入 `routerBlocked`、`time-budget` 走瞬态重试/network）、`dream.go`、`task_engine_failure.go`（`time-budget` 归 `FailureTransportLost`）、`engine_agy.go`（`detectACPDisguisedError`）；`engine_chat.go` 同轮重入 `started`/`updated` 清空旧 `m.Error`/`m.Output`；`models.go`/`driver_scope.go`/`superapi.go`/`super_dispatch.go`/`super_router.go`/`dream.go` 新增精简版 `modelAllowedEfforts`、`alignEffortToChoices`、`clampModelEffort`（区分 `nil` 未声明与 `[]` 明确禁用，保留 `agy` 默认模型 fallback 与空探测保护），在手动保存配置、启动参数构造及工人继承默认值处自动降档或清空不兼容 Effort。**剥离**：绝不引入 `router_fallback.go`、`agent_plugin.go`、`herdr`/PTY 屏扫、`acp_bridge`、`forge_comment` 审批令牌。 |

### 2027-01-01 精选采纳（上游 `v0.5.4` 及尾段，`beb7bcb9..091f1b82`）

覆盖 2026-12-31 纯新增段 `beb7bcb9..091f1b82` 共 46 笔 DAG 提交（27 非合并；含 `v0.5.4 @ 70f5a4df` 43 笔 + 发布后 3 笔 PR #82/#80/#83）。只读巡检后精准移植 3 项 P1（2 笔自研提交），未合并上游或切换运行版本。

| 自研 Commit | 上游依据 | 取舍与自研适配 |
| :--- | :--- | :--- |
| 后端 `de5a95f` | `b371f75a`（精简自研） | 落地 `collie backup` / `collie restore` 在线一致校验备份恢复 CLI：对活跃 WAL 库 `herd.db` 执行 `VACUUM INTO` + `PRAGMA integrity_check`，打 `0600` zip + `manifest.json`（SHA-256）；克制覆盖 `herd.db` 与 `router/{memory,dreams,skills}`，默认排凭据、`--include-secrets` 显式纳入；恢复端防 zip-slip/软链、以 `hub.lock` 拒写运行中 Hub、支持 `--dry-run`/`--verify-only` 与预备备份失败自动回滚。彻底剥离 `peer_migrate`、`hub_binding`/`--adopt`/`--socket`、`hubs.json`、`plugins/`/`agents/`/`providers/`/`custom.css`。 |
| 后端 + 前端 `19fd200` | `85e829bc`（SSE 局部）、`a52ee0c9`（原生局部） | (1) `/api/events` 与 `/api/super/events` 接入 512 KiB 单帧上限平滑降级 `event: resync`（带 ETag），`/api/state` 补齐 `ETag`/`304`，前端共享 SSE 监听 `resync` 并对 `BroadcastChannel` 扇出超限/抛错降级通知 Follower，按单飞防抖 + 可见性延后复用 `refreshSnapshot` 补读（剥离增量 SSE、自动降级与审批令牌）；(2) 原生 `codex app-server` / `agy acp` 出站附图超 8 张、单图 >4 MiB、累计 >10 MiB、超 RPC 预算、MIME 不匹配、引擎不支持或 Codex `-32602` 回退时追加显式 `[Note: ...]` 提示；主脑单批合批新增 `batchQuoteDeduper` 折叠同作用域重复 `[In reply to ...]` 引文（剥离 `acp_bridge`/`pi_rpc_bridge`/飞书入站/`SourceContext`）。 |

- **P2 暂缓/观察**：`85e829bc` 错误码细分（`overloaded`/529、`stream_cut`/EOF，本仓重试已正确，严禁引入自动降级）；`c4cf5e24` 前端静态跨文件 TDZ 守卫（本仓 `web/bundle.go` 仅 351 行无剥离器）。
- **本仓已覆盖**：PR #83（`091f1b82`，iPhone Safari `.qp-body` 高度塌陷，本仓 `04-brain-trajectory-quota.css` 已有 `flex: 1 1 auto; min-height: 0;`）。
- **跳过**：主脑自动配额降级（`85e829bc` 红线）、审批令牌双轨（`43dcc23c`/`85e829bc` 架构分叉）、`herdr`/PTY 屏判修复（`83731d7d`、`042a2e92` PR #80）、Pals `peer_migrate`（`b371f75a`）、Liquid Glass/插件条/Topic 文件抽屉/位图头像（`da67abde`、`a2af43dc`、`56ea1aff`、`772a3e6c`、`fa2c8d8f` PR #82）、12 笔大文件机械拆分及 `v0.5.4` `CHANGELOG.md`（`70f5a4df`）。

### 2026-12-31 精选采纳（上游 `v0.5.3`，`44f9f3df..beb7bcb9`）

覆盖 `44f9f3df..beb7bcb9` 共 90 笔 DAG 提交（12-29 23:37 缝隙 5 笔 + 12-30 窗口 71 笔 + 12-31 `v0.5.3` 尾段 14 笔）。只读巡检后精准移植 4 笔自研提交，未合并上游或切换运行版本。

| 自研 Commit | 上游依据 | 取舍与自研适配 |
| :--- | :--- | :--- |
| 前端 `99ac434`（已合入 `main`） | PR #77（`ba98bcd` / `97142d1`）、PR #78（`b0516cf` / `e2251e9`+`3f7a920`）、`9bf491d` 前端部分 | 输入框智能 Markdown 列表编辑与多级列表渲染（保留 Alpine Slate 原生 `::marker`）；待发送图片缩略图点击灯箱预览（复用 `#img-lightbox`，跳过 `.ri-file-chip`）；回复引用预览前端白名单兜底（拦截内部控制面文本、隐藏定时提示词）。 |
| 后端 `ea5b613` | `0e818e37`（`cc61baf1`+`49bca577`） | CLI 3.5s 热重启退避重连（`httptrace` 守 `gotConn && !readOnly` 防非幂等写重放，兼容 Windows `10061`/`10054`/`10053`，无 `token` 0ms 快败）；补齐 `queue ls`、多 ID 去重 `queue cancel`、`list -n` 及 `queue`/`list`/`stop`/`show` 末尾 `-h/--help` 参数重排。剥离 `acp_bridge`/PTY `--done` 去重/`--source scrollback`。 |
| 后端 `a24c6b0` | `764c988d`（`9bf700c`+`134a968`，12-29 缝隙补审） | Dream `<200 KiB` 索引优先分片输入（`dream/sessions/` `<180 KiB` 写前清旧分片、`Ended.Unflushed` 优先标注、低流量日维持内联、兼容远端 `/api/transcript`）+ `safeAutoCompactTokens(AutoCompactWindow)` 有效窗口单源夹紧。剥离 warm-send topic 更新与 Claude PTY `<task-notification>`。 |
| 后端 `cdb20a1` | `5dc2105f`、`9bf491df`+`2b17ff84` 后端部分、PR #79（`57848298`：`9b3f5f4c`+`41c3c2d9`） | 抽取 `hardBudgetOr402Pattern` 统一 HTTP 402/预算耗尽快败分类，并补齐手动 `RestartRouter`（`h == nil`）未结算触发器回队列（剥离 `router_fallback` 自动降级与 PTY 屏读）；回复引用预览用户可见白名单（`timer` 仅留 `定时` 标签，`system`/`watchdog`/`event` 禁投影，`resolveReplyQuoteLocked` 静默系统触发器并将 watchdog 重写为人类 `OriginEntry`）；Antigravity `Verification Required` 验证墙配对线索检测、即时取消与 30m 退避提示（适配结构化驱动与 `agy_probe.go`，无 PTY 屏刮）。 |

- **P2 暂缓**：多来源会话快捷入口（`525b7359` / `17b80ee0` / `05032bb1`）；`--opt` 首选项措辞（`115e7b75`）。
- **6 类红线跳过**：(1) Liquid Glass 视觉体系与动效；(2) Topic / 4+1 顶栏 / 左置小本本（`.notes-left` 等）；(3) Drawer 抽屉 / Parked Rows；(4) Pals 社交 / 飞书双向 WS；(5) `--suggest` 建议体系；(6) `herdr` / 第三方 Bridge（`acp_bridge` 等）/ 自动配额降级（`router_fallback`）。

### 2026-12-29 日报（`ab5c925f..44f9f3df`）

上游发布 `v0.5.2`（`a0941e7f`），另含发布后的 #76。只读巡检后局部采纳两项，未合并上游或切换运行版本。

| 取舍 | 上游依据 | 自研处理 |
| :--- | :--- | :--- |
| P1-1 已采纳 | `47cf498b` | 配对和后台转交后、打开回执库前独占 `node.lock`。冲突报告持锁者，退出码 79 停止守护重试，设备撤销仍用 78。 |
| P1-2 局部采纳 | #68 `91d77ced`、`47cf498b`、`4256d3e9`，测试参考 `f21c5119` | 主脑按原生失败终态识别模型配置、413、加密内容校验或解密失败、明确拒绝，立即告警。保留原消息、人工换模型与交接，不自动切换或重发。 |
| P2 暂缓 1 | #65 `e5e7386c`、#67 `9710e6f8` | 观察原生子进程识别和远端探测耗时，暂不移植 MCP 版本匹配与 6 秒探测预算。 |
| P2 暂缓 2 | #69 `76e69d41` | 配额与模型命令覆盖需先验证 Windows 凭据隔离和 `runAgyProbe` 退避。 |
| P2 暂缓 3 | `97283ec9`、`57696b2c`、`616db473` | 先测 `/api/super`、SSE 体积与滚动开销，再评估裁剪、按需补读及减少强制布局。 |
| P2 暂缓 4 | #75 `a1201074`、`fbf61db9`、`a48ba2de` | 观察网关鉴权后的路由恢复、大视频流式上传及文件按需刷新，保留现有分栏。 |
| P2 暂缓 5 | `6f693558`、`85f83c60`、`9e0b9f1d` | 设备硬件摘要和任务耗时展示待评估，保持现有精简视图。 |

- **继续暂缓 #66**（`ab5c925f` → `47cf498b`）。保留原生回执和唤醒策略，不引入 `no_turn_end_wake`、120 秒保温、隐式恢复发送或 8 KiB 交接上限。
- **跳过** #70 的 Today 归档、#71 的上游布局、#74 的服务重启别名、#76（`44f9f3df`）的 Antigravity 屏幕计数与托盘识别。跳过 Claude 弹窗、自动冷切与降级、插件和 Pals、话题与移动导航改版、分享卡片、提示词及配套测试调整。

### 2026-12-27 至 12-28 日报（`251bdc57..ab5c925f`）

| 日期 | 上游 PR | 取舍 |
| :--- | :--- | :--- |
| 12-27 | #58 `b7c46156` | 跳过。原生引擎无重叠启动时的工作区改名流程。 |
| 12-28 | #63 `65e13eff` | 跳过。保留飞书单向推送，不引入入站 IM 渠道徽标。 |
| 12-28 | #61 `4d61cd3a` | P1 局部吸收已完成。原生助手启动或引擎失败终止时，在现有失败通知中列出未投递普通追问的数量和标识。无额外唤醒、自动重发或休眠恢复机制，手动停止和撤回语义不变。 |
| 12-28 | #66 `ab5c925f` | 暂缓。维持原生终态回执与唤醒策略，不引入 `no_turn_end_wake` 开关。 |

### 2026-12-27 精选采纳（上游 `v0.5.1`，`6899fef1..251bdc57`）

从自研 `1654b608` 出发，只读巡检后按标签固定范围。完整 DAG 共 131 笔（118 个非合并、13 个合并），净差异涉及 252 个文件。首段 4 笔，中段 100 笔，收尾第一父链 12 笔、含侧线共 27 笔。上游后续提交留待下次。无上游合并，无双端切换。

#### 起始四笔 `6899fef1..78d1eac3`

| 提交 | 对照结果 |
| :--- | :--- |
| `bc40ce10` | 跳过。Topic 切换清理 `tdRootFetchTried`，本分支无该请求缓存。 |
| `9a8f2176` | 跳过。上游 Notebook 的 root LRU、triedKey 和 rev 竞态，未引入该状态机。 |
| `ed12c964` | 跳过。降级主题重试和 pendingSwitch 顺序依赖同一组件。 |
| `78d1eac3` | 跳过。自研 reply 没有外部聊天“复制并打开”按钮，也无需兼容开关。 |

#### 中段 `78d1eac3..936e7ff6`

| 提交 | 源码取舍 |
| :--- | :--- |
| `36e70533`、`b3e07ef5`、`53449cf8` | **P1 局部采纳**。原生会话交接只接受本轮终态，沿用串行关闭再启动。去除 herdr、重叠工作区与改名、话题路由、Claude 环境和冷缓存策略。 |
| `a58deb81`、`72ddcd25`、`518efc11` | **P1 局部采纳**。三节增量，Codex app-server 与 agy ACP 直接复用已有 TurnCompleted 终态及 FinalText。拒绝工具轮、故障、取消、未确认、异常草稿和中英文占位回复。保留现有 messages 内联与 Dream 剥离；`show --context`（`-C 1..10`）已于后续演进链收尾回采，未搬运单独的 ACP bridge、脚本测试或话题锚点。 |
| `efa94d29`、`2c4ea8d5` | **P1 采纳**。按整条及缩进行裁剪，含说明不超过 4 KiB，顺序使用收尾修订。 |
| `62309fe2`、`2cfe305e` | **P1 采纳**。无需工具写盘。Hub 的 `router_handoff` 槽记录前值 SHA-256（PreHandoffHash）、随机 ID、机器、引擎、原生会话、句柄、代际和时间。终态核对 turn 后按原始标记条件更新。仅本次新建的同机同引擎异会话持有消费凭据，2 小时过期，首轮发送前条件删除。Hub 重启清除遗留槽，不读磁盘草稿。保留记忆历史、12 KiB 常驻、默认 60% 或 272K 软顶、78% 或自动压缩安全线。空队列连续静默 5 分钟，达到实际硬线的 85% 后缩为 2 分钟。人工入队重置静默，在 sp.mu 内复查并占用发送位。后台待派仍按原软线先交接，硬线可先于人工。 |
| `e1b546eb` | **P1 采纳**。关闭的 details.md-fold 隐藏 summary 外子项，伪元素隐藏、归零并裁剪，check-web 覆盖两条规则；后续收尾补齐 `<details>` 内嵌 Markdown 代码块围栏解析（`fenceEnd`/`extractCodeBlocks`）防闭合标签被吞。 |
| `d8525770`、`5781610b` | **P2 局部采纳**。show 提示 send、resume 或新开。`spawn --resume NAME --or-send` 仅接受具名原生工人、任务文本和可选 thread。在线复用队列并刷盘，结束走原 resume，代际变化拒绝误投，外部会话与额外派发参数不混用。无 hibernating。 |
| `7dca7f4a`、`7b1de795`、`936e7ff6` | **P1 / P2 局部采纳**。TestMain 清洗宿主 COLLIE_*，仅保留 COLLIE_TEST_ENGINE_HELPER 和 COLLIE_TEST_ENGINE_DIR，其他夹具使用独立测试键。临时空 HOME 创建失败即停止。`list --limit N` 对筛选后的工人按创建时间取最近 N 个，保留待验收信息，`timer show ID` 从只读列表精确取完整记录，含停用项。跳过 approval_token 双轨、其测试以及屏幕 waiting 防抖。 |
| `81ce0cc9`、`98d8724a`、`ccd07c5a` | 保留自研 list 过滤与 show 全文。原生驱动按结构化终态、回执和任务代际结算，无上游 pane 误报、配额菜单识别和自动按键路径。跳过 Claude auto-memory 和工作区环境。 |
| `a54a5ba9`、`ed9fb8d9`、`691f4cf7`、`f5853e7e`、`df386a70`、`206f4dbc`、`12007805`、`ac0cda06`、`e4bfa04b`、`4adb0abf`、`d4a535f5`、`38b63957` | 跳过引用重构、Pal 提及、主题菜单/改名/切换与抽屉、多节点副标题、主题切换清理和 working 动画，未复用这些组件。 |
| `99f0f93e`、`e5b41bbc`、`a5791d16`、`841a0615`、`3401d02d`、`c1427b50` | 跳过话题冷却、共享来源归属、显式 topic 与 worker-only 视图迁移。 |
| `b70579ce`、`0842d29a`、`947d9546`、`a3f0841c`、`10cb2b20`、`f46800a7`、`df1dd628`、`8659f32a`、`6207ddc3`、`95df2702`、`cc2d18ea`、`248a5284` | 跳过移动首页、终端组、Today 入口、返回栈及轻抽屉。 |
| `a84d1927`、`e769b0d2`、`872c9166`、`f2e0f528`、`49f952d2`、`c99eae89`、`fa5bd9b6`、`1c9e219e`、`d9888beb`、`a813fe10`、`8f9862fd`、`d9e80f06`、`e97f773b`、`e38b71f0`、`baa8d08c` | 跳过 Today 聚合、摘要、跨时区日期、缓存、折叠和动画链。 |
| `64d5359c`、`5ddb45ec`、`3713529b`、`36b547f4`、`0d1534cf`、`df5facdf`、`7744c062`、`107177ec`、`732c01ea`、`21ec46ae` | 跳过 Pals 圈子、审批、背压、配对恢复与成员界面。 |
| `864ecfd4`、`519b0ded`、`e5da33d9`、`8c60ca8a`、`fb8791ba`、`ebb410dd`、`46cebb68`、`28cbb2cf`、`c28b099d` | 跳过 suggest 文案/对比度、侧栏契约、头像弹层、HTML 卡片抽屉、Notebook 主题定位与历史布局。 |
| `53eb6d61`、`5aa7061b`、`633aa106`、`378db5e0` | 跳过。自研由 Node 直接运行 check-web，无 internal/nodetest 进程组和 waitid/kevent 封装。 |
| `1e881001`、`848cf2e1` | 跳过新增人类输入日统计接口及 DST 修复，无对应读端。 |
| `f7440bff`、`346eb276` | 跳过已下线引擎和插件图标。 |
| `d7f26873`、`4d48575c`、`9457ef3b`、`4e8d1960`、`1e00f0ff`、`5049cfe3`、`77c6ae12`、`c4b2b96b`、`eebd2786` | 跳过移动路由动效、底部面板、下拉菜单、拖拽和对应契约测试。 |

#### 发布收尾 `936e7ff6..251bdc57`

下表按第一父链逐笔列出，第二列包括各自新带入的侧线，覆盖整个区间。

| 主线 | 侧线 | 结论 |
| :--- | :--- | :--- |
| `178b4dba` | `0c62ea8d`、`ff73b817` | 跳过 perf-top3。无上游 Notebook 偏移、Today 停放/恢复和移动抽屉。自研 `updateSelectionQuote` 已经由 selectionchange 延迟触发，同一消息范围确认后才转字符串，无热路径同步选区查询。 |
| `777990de` | — | 跳过 Today 页头、待处理过滤、页脚。 |
| `79f69e31` | — | 跳过 Today replyTo、签名排序、触屏目标修复。 |
| `03aa6e29` | `7e064e81`、`12ad1dd2` | 跳过 reply-pane-guard。无 herdr 调用 pane 或 ablation 启动器。自研 superReply 无本地 files 参数，沿用上传路径，不扩展成本地文件快照与 Notebook 排除规则。 |
| `adc20545` | `24105a0d` | 跳过移动底部面板固定高度和滑动栈。 |
| `0fb6fd5f` | — | 跳过 Today 日期步进排版。 |
| `0281a2a5` | `4d19ae10`、`a85d9d14`、`f878b37f`、`7be53e60`、`c06d150f`、`84f6e8fc`、`d0366ba8`、`df0153d7` | 跳过跨渠道亲和路由与去重、Telegram、微信 ClawBot 及其域名/重定向校验，维持飞书单向。 |
| `3ffedbd5` | — | 跳过上游引擎菜单防穿透测试。 |
| `2d7950c0` | — | 跳过仅格式及注释变化。 |
| `04bf653f` | `e9459376` | 跳过 Today 摘要操作位置调整。 |
| `c2a20266` | `8e43f710` | **P1 局部采纳**。短提示词限定只输出增量，三节先各保留一条，再按 Decided、Open、Active 补足。复用本地原生驱动测试，无外置消融工具。 |
| `251bdc57` | — | 版本说明，仅作为巡检基线，未给自研分支打发布标签。 |

#### 演进链历史暂缓项回采（2026-12-27 收尾）

在 `37aae707` 基础上联动回采此前跨版本暂缓且与自研纯原生架构契合的 4 项收尾改动：

| 回采能力 | 对应历史暂缓项 | 采纳方式 | 自研适配 |
| :--- | :--- | :---: | :--- |
| **交接首轮近期对话与聊天事务静默重置** | `v0.4.16` 会话启动窗口（`0f2973c9`） | 局部采纳 | 仅自动轮换新会话（`re.rotated`）借用既有 4 KiB `messages` 槽位内联近期人机对话（最多 10 条/5 轮人类，排除未投递队列与临时消息，不落盘且可被 Dream 剥离）；`commitChatLocked` 同步重置真实 `routerEngine.idleSince`，`canStartHandoverLocked` 以 `chatMu.TryLock()` 避免在聊天提交空窗启动软交接。 |
| **批量 `show` + 任务摘要 + 按消息查上下文** | `v0.4.16` 批量 CLI、`v0.5.1` `show --context` | 已采纳 | 新增 `collie show [-C 1..10\|--full] ID...`（并发度 4、按序输出）；默认传 `?fold=1` 折叠 >1 KiB 原始任务文本，`--full` 展开；`-C`/`--context` 支持按 `eID`/`tID` 跨内存与只读库查询主聊天前后窗口（24 KiB 上限，排除事件/临时/其他线程）。 |
| **原生续发队列策略与撤回** | PR #44（`c3ecbbf2`）与 `v0.4.15` 忙碌发送策略、队列取消与超时提醒 | 已采纳 | `collie send --if-busy warn\|fail\|queue`（`OPTIONS /api/super/send` 协商 `X-Collie-If-Busy: 1`）、`spawn --resume NAME --or-send` 默认 `warn`；`GET /api/super/triggers?queued=1` 对等待 ≥45s 的可撤回原生续发标 `overdue: true`；`POST /api/super/queue/cancel/{id}` 与 `collie queue cancel tID` 仅撤未认领可撤回续发（查 `tasks`/`engine_deliveries` 防重启旧快照误撤，并纳入活动主脑 `router/cli/` 权限）。 |
| **`<details>` 嵌套代码块围栏解析修复** | `v0.5.1` `e1b546eb` 折叠加固延续 | 已采纳 | `web/js/05-agent-conversation-files.js` 抽取 `fenceEnd`/`extractCodeBlocks` 支持 Markdown 块内嵌套 ```` ``` ````/`~~~`、区分流式与非流式未闭合回退并跳过 `</details>` 前孤立围栏，`scripts/check-web.mjs` 补齐回归用例。 |

### 2026-12-26 精选采纳（上游 `v0.5.0`，`37cafbee..6899fef1`）

从自研 `671f7c8a` 出发，只读巡检 116 个提交（94 个非合并、22 个合并）。按提交区间分两段核对，未合并上游。此处记录代码巡检进度，双端切换另行发布。

| 采纳 | 上游参考 | 自研适配 |
| :--- | :--- | :--- |
| P1 记忆三重护栏 | `1ada6d09`、`11f61489` | Handover、Dream 前后用独立 `router/.memory-history.git` 对 `router/memory` 存差异，单锁、禁后台 GC、清陈旧锁、缺 Git 静默跳过。历史目录不入节点同步。仅纯 `webhook:*` 批次在原生派发前保存 instructions.md 字节、存在性和 SHA-256，利用现有 kv 跨 Hub 重启恢复。结算、重试、人工插队、交接、Dream 和主脑故障边界核验，异常原子还原并向主会话告警。编辑器保存与回滚互斥，按代际隔离旧回调。远端主脑通过现有 router-sync/v2 核对节点副本，只接受与上次已同步哈希一致的原文，节点不可核验时告警。运行时提示沿用常驻合计 12 KiB、单文件内联 8 KiB、开放任务 4 KiB、主题笔记 16 KiB。 |
| P1 共享 SSE | `cc63a0a6`、`2a00899c` | 沿用同源单流、Web Locks 和 HTTP 租约。隐藏时忽略 online，独立模式后台及页面冻结时释放选主与计时器，恢复时刷新活动时间、重启看门狗并补读快照。旧代锁授予和拒绝回调均失效。 |
| P2 主脑提示词 | `2a98d2a3`、`496730d6` 局部 | 主题笔记记录用户术语，重活前核对。后续轮次优先 send / spawn --resume 复用上下文与缓存，独立评审、验证或无关任务新开。保留 8 KiB 渲染上限。 |

#### 12-23 至 12-24 跨日补审（`37cafbee..6ef08fae`，67 个非合并、18 个合并）

| 上游提交 | 去向与依据 |
| :--- | :--- |
| `bd7611bf` | **部分已覆盖**。自研 `contextUsage` 对 agy 直接读 SQLite，绕过 transcript 缓存。**暂缓**用普通 Window 代替缺省 AutoCompactWindow，会改变排队人工消息的 78% 硬交接时机。保留原生进度看门狗，跳过屏幕停滞判断和 UI。 |
| `876ba264` | **已覆盖核心场景**。原生派发检查忙碌状态和发送回执，进程丢失走未答重排队。跳过 herdr 重连、弹窗识别、旁路授权和 TUI ACK。 |
| `17951dad`、`8ac1c9c1` | **部分已覆盖**。本地 Worker 正则已识别括号内 429，timer 使用标准 FlagSet 解析前置参数。暂缓并发槽、重试抖动、队列告警、打断、活动 transcript、report 探测拦截与 CLI 语法调整。跳过 oneshot、隔离 socket/tmux 和插件清理。 |
| `386960e3`、`2d391aa8` | **暂缓**网络/VPN 切换后重建并续接的策略，需单独验证派发回执、剩余重试次数与模型手选。保留现有瞬时错误重试。跳过 Bridge、服务代理清理、跨 Hub 回跳及混合拓扑 UI。 |
| `9f4d9c92`、`82021ea8` | **跳过**。汇报后按时间戳判定工作的改动耦合 oneshot 休眠与 GC，插件 effort、Pi 窗口、herdr 名称折叠与启动改造无对应入口。 |
| `fa5dee1d`、`3f105309`、`83103008`、`b86cd1ad`、`1ca0c0ca`、`f2950462` | **跳过**话题索引升级与回填、Peer 回执、同话题休眠候选注入及话题、色彩、选项提示词实验。 |
| `fadca81e`、`e57f9457`、`9bf2cb0b`、`5de1019e`、`e1fb21f9`、`18743e14` | **暂缓交互改动**。选项回执重选、委托高亮、话题已读与引用、持久待办和联动提醒涉及前后端语义，保留现有 pending 与 messages。 |
| `bf1591ef`、`16fb36c5`、`d5a6f1ca`、`b72efe9e`、`91da6376`、`51662ddf`、`666f61f8`、`428e882b`、`4464dcd7`、`cdce1cbd`、`aaac6a30`、`af368894`、`5d0381a7` | **跳过** Topic Stage、面包屑、置顶切换、同话题引用、阅读位置及交互动效。 |
| `af416a2a`、`5b5bc21b`、`58f4f557`、`d02da225`、`d89aa37b`、`709d3fbf`、`c3b55352`、`55899bab`、`1bd428cc`、`4af07e53`、`7091215d` | **跳过** Notebook 聚焦和分区、抽屉媒体停止、时间线滚轮与 Pals 会话样式。 |
| `cd973c4e`、`573a1b92`、`c1214965`、`2d862769`、`0b028733`、`bf39a4ca`、`97e50cc1`、`19699e77`、`3da5f92b`、`ffd89af3`、`c57fbe7b`、`32f9eb15`、`6ef08fae` | **跳过** parked 行、话题重排与发送跳动、思考指示、侧栏和模型标记、搜索懒加载、七分支集成、i18n 与 845 KiB 五包预算。 |
| `527e299b`、`3276c12a`、`e0ba6ccc`、`3ab5ef7e`、`f9c9b082`、`4e4bf8e1`、`86d1ab6c`、`630ab1ed`、`3a91d452`、`011aac61` | **跳过**分享卡、表格、SVG 样式放宽、消息操作、收藏、徽标排版与缩略图右键。 |

跨日段未额外移植。18 个合并提交按上述所属功能归档。

#### 12-25 及版本收尾（`6ef08fae..6899fef1`，27 个非合并、4 个合并）

除已采纳的六个参考提交外，余项如下。

| 上游提交 | 去向与依据 |
| :--- | :--- |
| `a59bd785`、`e6e93742`、`6c9359be`、`9fe74041`、`6d9145d5`、`fe1bad8d`、`c116ae63` | **跳过** iOS PWA 启动屏自愈、话题骨架与切换动画、抽屉和侧栏抖动、演示站及相应合并。 |
| `6d520649`、`fa74ba07`、`8f871f1f`、`450d27a6`、`b269c1e8`、`e5472743`、`b506a057`、`4b3ca048` | **跳过**建议生成、内联建议、Tab 接受、可见性与因果约束、i18n 文本或属性消重。同步跳过 `496730d6` 中的建议与多端规则。 |
| `7131fd3f`、`4646f8c2`、`3ad07552`、`c2edb5cf` | **跳过** PR #53 的 oneshot 分类、辅助进程探测、计时器重设与退休逻辑。 |
| `d822308b`、`556ae69d` | **暂缓**分模型用量面板及其历史回填、缓存原子写和输入校验，本地没有这套缓存。 |
| `ff3d7490`、`913516c2`、`5827e839`、`6899fef1` | **跳过**五包 gzip 上限 885/960 KiB 变更，保持自研单包。仅以发布说明提交标记巡检基线。 |

### 2026-12-24 精选采纳（上游 `v0.4.17`，`41ccbc4b...37cafbee`）

从自研 `22e409e3` 出发，只读巡检 63 个提交（61 个非合并提交）。本次仅移植下列 4 项 P1。巡检基线不代表双端运行版本。

| P1 | 上游参考 | 本地适配 |
| :--- | :--- | :--- |
| 主脑交接 | `7ebb0efc`、`d0d4fde7` 第一部分 | 派发前先 `routerSettled`，刷新用量。保留默认 60% 软水位和 78% 硬水位。软顶默认 272,000 tokens，`rotate_max_tokens` 优先于 `COLLIE_ROTATE_MAX_TOKENS`，设置为 -1 可关软顶。软水位让人工消息先走，后台批次等交接。达到硬水位或压缩安全线时人工消息也排队。安全线按 `max(ceil(70% × A), min(ceil(82% × A), A − 50000))` 计算，A 为自动压缩上限。原生 Codex 所在机器从 `CODEX_HOME/config.toml` 或 `~/.codex/config.toml` 读取顶层及活动 profile，参数逐项覆盖，实测窗口优先。 |
| Hub 重连与鉴权 | `b9ac6643`、`9c33a068` 鉴权部分 | `local_ui` 拨号遭拒时最多退避 5 次，等待合计 2.2 秒。已连接后仅重试无请求体的 GET/HEAD。代理错误脱敏并标记 `hub_unreachable`，合并断连提示，恢复后清除。区分本地鉴权、网关挑战与业务 403。临时断图按 500/1200/2500 ms 重试，恢复时按原节点重读。 |
| Dream 输入 | `00746f75` 的 `dream.go` 部分 | 人机对话 1,600 条，事件折叠后 300 条，保留错误和原顺序。锁内取内存快照，锁外从只读池补齐 600 条工作集以前的记录。会话日志默认 240 KiB，窗口达到 350K、500K、900K 时分别为 384、576、640 KiB。保留 `stripInlineMemory` 和独立的记忆审计预算。 |
| 图片与共享 SSE | `f0170723` 的 `files.go` 部分，`f19dc136`、`a0b9376e`、`0ac41cee` 共享流部分 | `/api/file?as=image` 在鉴权、路径与版本校验后对响应字节计算强 ETag，支持私有缓存 300 秒及 304。沿用版本化原图和前端缩略图缓存。仅同源 `/api/events?workers=index` 经 BroadcastChannel 共享，优先 Web Locks，局域网 HTTP 用租约选主，能力不足回退原生连接。换主或漏帧用 REST 补齐。选主心跳不刷新 35 秒假在线计时，重连由主标签合并执行。 |

**补记局部采纳**　自研 `9909154e` 已落地 `v0.4.16` 的会话启动内联思路（`0f2973c9` 局部）。主脑新会话首轮内联公共记忆，单文件 8 KiB、合计 16 KiB，消息 4 KiB、动态任务索引 3 KiB。常驻公共预算 12 KiB，Dream 单任务 4 KiB、单笔记 16 KiB。未采用上游 20/40 KiB 放宽；自动轮换首轮近期对话尾窗已于 2026-12-27 收尾局部采纳（复用 4 KiB `messages` 槽位，不扩总预算）。

**其余跳过**　不引入 `--oneshot`、Pi、ACP 桥接探测、自愈与远程插件、herdr、网页终端、Pals、自动配额降级、按负载自动选机、计时器更新及 Router 提示词实验。跳过上游抽屉、Notebook、执行时间线、话题与审批体系、样式动效、额度与历史列表改造、前端拆包、`ended_worker_index`、广播增量协议、自动刷新页面和演示站变更。保持单包、全量快照、手动选机与模型，无新增依赖或数据库迁移。

### 2026-12-21 精选采纳（上游 `v0.4.16`，`c77a7ea3...41ccbc4b`）

只读巡检共 18 个提交（排除合并后 16 个），按本地架构移植 1 项 P0、3 项 P1。

| 优先级 | 上游参考 | 本地适配 |
| :--- | :--- | :--- |
| P0 | `798b6d97` | SQLite 观察器保护普通与预编译查询的取消边界，请求读走只读池。写连接重建恢复 PRAGMA，事务即时取锁。Hub 启动前独占 `hub.lock`，保留 16 MiB PASSIVE 检查点，跳过紧急 TRUNCATE。 |
| P1 | `aeaca7aa` | Codex 历史与待答检测支持 `message_user:request_user_input` 及 `_async`，区分异步确认和真实答案。 |
| P1 | `73d5def4` | `/api/super` 复用 2 秒内广播快照，状态变化失效，完整视图与 `workers=index` 独立校验 ETag、返回 304。 |
| P1 | `36d9a05a` | 原生引擎启动区分限流与额度耗尽。看门狗跟踪并行工具和近期原生进度，主脑节点与模型仍由用户手动选择。已移植主聊天出站图片块与大小限制，agy 按 ACP 图片能力发送，Codex 用 `localImage`。未移植入站图片落盘。 |

P2 暂缓审批租约与计时器预筛；**批量 CLI**（`collie show ID...`）与**会话启动窗口**（自动轮换首轮近期对话）已于 2026-12-27 收尾采纳/局部采纳。跳过终端识别与跳转、Worker Drawer、话题增量协议、前端拆包和样式、飞书入站、插件、自动降级及放宽上下文与交付限制。

### 2026-12-20 精选采纳（上游 `v0.4.15`，`c3ecbbf2...c77a7ea3`）

本轮只读巡检共 93 个提交（脚本排除合并后为 83 个），单点移植 3 项 P1。

| P1 | 上游参考 | 本地适配 |
| :--- | :--- | :--- |
| Hub 历史查询 | `72e990a1` | `Show` 锁内取快照，worker 未命中时释放 `sp.mu`，经 `readDB()` 回查后复核同名新实例。恢复、派发与工作树校验共用该路径，详情和列表也走读池，写池仍为单连接。 |
| Antigravity 后台探测 | `d1d0ff2d` | 额度（含旧版 `/usage`）和模型探测预检凭据，仅对子进程禁用浏览器与自动更新，遇登录提示立即取消。鉴权失败共享 30 分钟退避，超时按命令退避，凭据变化立即失效。保留正常 ACP 与手动登录。 |
| CLI 入口 | `e60c5cec` | 未知非参数子命令写入 stderr 并退出 1，避免误启 Hub。保留无参、`serve`、`node`、`daemon`、已注册命令和参数入口。 |

- **P2 暂缓**：远端状态超时隔离、`/api/super` 304 快速路径（已于 `v0.4.16` `73d5def4` 采纳）、SSE 精简与额度按需加载；**忙碌发送策略、队列取消和超时提醒**已于 2026-12-27 收尾采纳（纯原生续发路径）。
- **已覆盖**：待投递队列只读分页、夜间 Dream 日志校验及有限补跑、Codex 额度探测启动 app-server 时禁用更新检查。
- **跳过**：自动配额降级与冷切换、Pals、话题抽屉、重型前端交互及上游演示站改动。无数据库迁移。

### 2026-12-18 精选采纳（上游 PR #44，截止 `c3ecbbf2`）

从 [PR #44 的提交 `c3ecbbf2`](https://github.com/lihuanyu0w0/collie/commit/c3ecbbf2d4309fa4a4744197f7920f3a47c4fc0d) 先行采纳**待投递队列查询**（本地提交 `44e425a0`）；**忙碌感知发送（`--if-busy`）、队列被动超时检测（`overdue`）与 `queue cancel` 三项已于 2026-12-27 演进链收尾按纯原生路径全部采纳**。

- `GET /api/super/triggers?queued=1` 和 `collie queue list` 只读现有触发器队列，包含最近 120 条以外仍待投递的记录。默认收件箱接口保持原样，前端和数据库结构不变。
- 按触发器数字 ID 降序返回，默认每页 50 条，`limit` 可取 1–240。用 `target` 精确匹配目标，尚未指定目标的记录按现有队列计数规则归入 `collie`。有下一页时，将 `next_before` 作为下一次的 `before`，例如 `collie queue list --target collie --limit 20 --before t123`。
- 每条仅含 `id`、`at`、`wait_seconds`（自触发器创建起算）、`targets` 和 `status`。CLI 遇到旧 Hub 返回的收件箱会报错，避免输出消息正文。

### 2026-12-17 精选采纳（上游 `v0.4.14` 后日常增量，截止 `14a6ea7d`）

统计窗 `2026-12-17`（北京时间）上游新增 **15 commits / 3 PR / 0 Release**（正式发布基线维持 `v0.4.14`）。本批次单点局部采纳 **1 项 P1** 核心调度与错误分类加固，另 **1 组 P2 暂缓/后续处理**、**2 组按自研红线跳过**：

| 优先级 | 能力 | 上游参考 | 采纳方式 | 本地 Commit | 自研适配范围（零 `herdr` 纯结构化原生引擎 + Alpine Slate） |
| :---: | :--- | :--- | :---: | :---: | :--- |
| **P1** | **夜间 Dream 补跑调度缺口修复与原生错误分类止损** | `88dc155a`（仅借鉴核心调度与错误分类思路） | 局部采纳 | `c183399` | `internal/collie/dream.go` 修复 `dream_dispatched_slot` 与 5m/20m 退避冲突：仅在确认原生引擎本轮已终止（`TurnCompleted`/终态 `Fault`/404/`snap.Closed`/`ActiveTurn==nil` 且关闭确认）、未产出本次纳秒级有效 Dream 日志且错误可重试时放行当前时段补跑，引擎状态未知或仍在运行时保留派发标记严禁重复派发；保留 `TurnCompleted.Status/Error` 与 `Fault.Code/Message` 并复用 `worker_error.go`/`task_engine_failure.go` 区分瞬态限流/异常退出（有限补跑）与永久鉴权/硬配额/模型不可用/上下文与 OOM 错误（立即止损推进 `last_dream`）；保留 18h 补跑窗口与重启恢复，统一持久化总重试上限（`dreamNightlyMaxRetries=2`、重启恢复子上限 `1`）防重启突破预算；手动 Dream 保持即时可用且不重置/扩大夜间预算、避免双实例并发；**严格跳过**上游 `herdr` 屏幕读取、PTY 状态识别、工作区清理与全目录日志扫描；补齐跨平台（无 Linux 专属 stub）`dream_test.go` `-race` 回归测试。 |

**2026-12-17 同批暂缓（1 组）与跳过（2 组）记录**：
- **暂缓 / 后续处理（1 组）**：(1) **P2** PR #42（`a944d64f` 主脑工作状态与三级健康指示，后续结合自研 Alpine Slate 顶栏/状态展示按需适配）。
- **跳过（2 组）**：(1) PR #39（`3350bcd6` 话题抽屉双向分页，按自研红线不引入上游抽屉体系）；(2) PR #43（`14a6ea7d` 话题重命名与 409 合并确认，依赖上游话题抽屉交互体系，按红线跳过）。

### 2026-12-16 精选采纳（上游 `v0.4.14`，截止 `11a5b5c`）

本批次单点精准移植 **3 项（1 项 P1 + 2 项 P2）** 可靠性与体验加固，另 **2 组暂缓**、**7 组按自研红线跳过**：

| 优先级 | 能力 | 上游参考 | 采纳方式 | 本地 Commit | 自研适配范围（零 `herdr` 纯结构化原生引擎 + Alpine Slate） |
| :---: | :--- | :--- | :---: | :---: | :--- |
| **P1** | **缩略图点击抗浏览器扩展劫持加固** | `c846703` | 已采纳 | `d75f6fb` | `web/css/02-panels-overlays.css` 给 `.thumb img` 补 `pointer-events: none; user-select: none; -webkit-user-select: none; -webkit-user-drag: none;`（全尺寸灯箱 `#ilb-img` 保持可右键保存/复制）；`web/js/05-agent-conversation-files.js` 给 `thumbBtn` 与 Markdown 远程图缩略图 `<img>` 补 `draggable="false"`，并将 `.thumb[data-img]` 打开 Lightbox 的点击委托移至 `document` 捕获阶段（不 `stopPropagation`，保持外部菜单关闭与既有交互完全兼容）。 |
| **P2** | **夜间 Dream 重启单次自动补跑** | `f4dbdf9`（仅后端重试思路） | 局部采纳 | `932df89` | `internal/collie/dream.go` 与 `super.go` 结合自研原生 `EngineDriver` 和 `dream_dispatched_slot`，新增持久化 `dream_recovery_retry` KV 与启动恢复 `recoverInterruptedDream()`：夜间 Dream 在触发窗口内发出后若因 Hub 重启中断且未推进 `last_dream`，窗口内最多自动补跑 1 次；补跑再次中断或超窗时止损推进 `last_dream` 防死循环；正常完成、静默日或跨周期自动清理重试计数；**严格跳过**上游 `herdr` 孤儿工作区清理与 `f4dbdf9` 全部前端补丁；补齐 `dream_test.go` `-race` 单测。 |
| **P2** | **`ROUTER.md` 主脑回复指引微调** | `a6aa1bd`、`904304b` | 局部采纳 | `e682809` | `internal/collie/cli.go` `routerDoc` 在不膨胀字数（~6.6 KB 内）的前提下，于「Talking to the human」及 `reply` 工具说明补齐两点：① 紧邻连续对话轮次跳过前情复述、直接给结论；② `--opt` 除决策外也适用于明确的可执行下一步（推荐项放首位），纯 FYI 不用 `--opt`/`--check`；**严格跳过**上游 `[label](#eID)` 行内引用胶囊规则；同步 `cli_reply_heredoc_test.go` 契约断言。 |

**2026-12-16 同批暂缓（2 组）与跳过（7 组）记录**：
- **暂缓（2 组）**：(1) iOS PWA `theme-color` 同步 / 竖屏单缩略图适配 / iOS 选段引用防误触（`e5669f0`，缺本地 iOS 复现环境，按需观察）；(2) 正文与堆叠回执外松内紧间距微调（`21101a3`，自研 Alpine Slate 已有独立间距体系，按需观察）。
- **跳过（7 组）**：(1) `v0.4.14` 发行日志、静态 Demo、Retina 资产与 README/llms 翻新（`11a5b5c`、`5226a84`、`dacdfed`、`dcba2a8`、`f215eca`、`d363823`，上游文档/演示站点）；(2) PR #41 自定义助手昵称在侧栏/抽屉/搜索/引用中的透出（`30e5619`、`6224ddb`、`50c8319`，依赖上游自定义身份、线程抽屉与搜索模块）；(3) Pals 跨用户聊天卡片重设计与窄容器行堆叠（`8d7401d`、`2091c6c`、`3395edd`，按红线跳过 Pals 社交模块）；(4) 飞书无效 Token 缓存驱逐重试（`6b43f17`、`37fcd23`，自研仅用轻量 `lark-cli` 单向推送，不引入飞书长连接/API 客户端）；(5) 搜索空态总览与个人时间线拆分（`bc36d5a`、`fd43e4b`、`dcb5b21`，不引入上游重型搜索 UI）；(6) `f4dbdf9` 其余部分（上游线程抽屉/搜索/iPad/PWA 前端补丁与 `herdr` 孤儿工作区清理，零 `herdr` 且不引入上游抽屉/搜索）；(7) `a6aa1bd` 行内 `[label](#eID)` 引用胶囊规则（按红线不引入行内引用胶囊）。

### 2026-12-15 精选采纳（上游 `v0.4.13`，截止 `e3fade9`）

本批次单点精准移植 **2 项 P1** 可靠性/可观测性能力：

| 优先级 | 能力 | 上游参考 | 采纳方式 | 自研适配范围（零 `herdr` 纯结构化原生引擎） |
| :---: | :--- | :--- | :---: | :--- |
| **P1** | **主脑动态事件批次头冷数字仪表盘（按有效交接上限折算）** | `0e0bc6e`、`fce6672` | 已采纳 | `internal/collie/handover.go` 抽取共享 `effectiveRouterRotateTokens` / `shouldRotateForSize` 确保自动交接与仪表盘折算使用同一事实源（自动交接关闭时回落至原始窗口）；`internal/collie/super.go`、`router_engine.go`、`super_router.go` 在动态 `[collie] N new event(s)` 批次头附加极简冷数字遥测（`ctx pct% (used/cap)`、在途各状态 `workers` 计数、当前会话 `turn N` 且在持久化会话中续传轮次、未知轮次省略），静态系统前缀保持原样保护 Prompt Cache；补齐 `router_meter_test.go`。 |
| **P1** | **`agy` `ERROR_MESSAGE.error` 兜底与 `NOT_FOUND (code 404)` 精准分类/单次短退避重试** | `0429a65`（仅原生驱动通用修复） | 局部采纳 | `internal/collie/chat.go`（及 `sidebar_observe.go`）在 `agy` `ERROR_MESSAGE` 解析中补齐 `e.Error` 兜底并显式置 `Error: true`；`internal/collie/worker_error.go` 与 `super_router.go` 精准识别结构化 `NOT_FOUND (code 404)` 与 `Agent execution terminated due to error`（避免误伤正文裸 `404`），常规 404 直归不可重试，对 Google/Antigravity 瞬态短语 `NOT_FOUND (code 404): Requested entity was not found.` 支持单次短退避重试（`MaxRetries: 1` 与 `workerRetryWaitsFor` 上限生效）；**严格跳过** `0429a65` 中所有 `herdr` PTY、`paneHasLocalWork`、`worker_gc` 休眠相关改动；补齐 `agy_transcript_test.go` 与 `worker_stability_test.go`。 |

**同批及前期巡检跳过 / 暂缓记录**：
- **2026-12-13 ~ 2026-12-14 跳过批次**（PR #35~#38 及相关提交：`5d5e2c5`、`eedde2d`、`be0fa90`、`1eded8e`、`2731eeb`、`d2282e5`、`04e9eae`、`372cde8`、`fb19c22`、`876ddfe`、`354f97a`、`5b39276`、`11665e4`、`f0ed570`、`827d0c4`、`62f5a09`、`acbcbcc`、`031b97c`、`fb54eaf`、`fe0691a`）：含本地插件消息操作槽位与自更新、飞书双向/反馈群与卡片图、前端 `#` 行内引用胶囊/外部引用条/Grounding 徽章/iOS PWA 视口/Notebook 主题分组 Cmd+K、多 Hub 快速切换器及 `herdr` 专属 Worker 状态机修复，均按防膨胀红线或去 `herdr` 架构跳过。
- **2026-12-15 其余 7 组暂缓 / 跳过**：(1) PR #40 插件消息动作悬停预览（`f53f2eb`、`03dc23e`、`e3fade9`，跳过插件生态）；(2) `v0.4.13` 发行说明（`c3657df`，上游文档）；(3) 线程抽屉主题闪烁修复（`359d76f`，无上游抽屉）；(4) 多 Hub 触发器与滚动到底部样式（`524e2df`，Alpine Slate 独立样式）；(5) iPad 搜索列表与软键盘视口补丁（`5f20c50`，缺本地复现且属上游搜索 UI）；(6) `.super-jump` 居中样式（`bd80520`，上游专有样式）；(7) `0429a65` 其余 `herdr` PTY / `interim` 静默结算 / `worker_gc` 休眠提醒部分（自研已彻底去 `herdr`）。

### 2026-12-13 精选采纳（上游 2026-12-12 `v0.4.10` 批次）

本批次上游 `lihuanyu0w0/collie` `v0.4.10` 共巡检 24 项提交：单点精准采纳/局部采纳 **4 项（P1+P2）**，其余 **20 项**暂缓或按自研红线跳过（跳过上游自动化收件箱前端 UI、Notebook `--topic` 分类规范、Pals/飞书双向 WS/插件/第三方 Bridge/重型前端与 `herdr` 专属路径等）。

| 优先级 | 能力 | 上游参考 | 采纳方式 | 自研适配范围（零 `herdr` 纯结构化原生引擎） |
| :---: | :--- | :--- | :---: | :--- |
| **P1** | **`collie reply` 默认单引号 heredoc stdin** | `71f94fe0` | 已采纳 | `internal/collie/cli.go` 新增 `replyUsageText` 与 `parseReplyWithOutput`，更新 `routerDoc`、`collie reply --help` 与 `README.md` 示例，默认推荐 `- <<'EOF'` 并明确禁止含反引号/`$`/多行 Markdown 时使用双引号位置参数；补齐 `cli_reply_heredoc_test.go`。 |
| **P1** | **不可用 Worker 目标的排队触发器结清** | `3031f462` | 局部采纳（纯 Go 后端） | 在 `worker_lifecycle.go`、`super.go`、`superapi.go`、`task_runtime_engine.go` 中于 Worker 确认 `stop` 或永久 `failed`/`gone` 后自动结清指向该不可达目标的 `queued` 触发器（并修复 `db.go` 历史排队触发器载入顺序），防死触发器长期挂起并污染 `Queued` 计数；**跳过**上游自动化收件箱前端 UI。 |
| **P2** | **Router 与 Dream 提示词自包含与首句上下文锚定** | `28e2041c`、`3c1b038e` | 局部采纳 | 在 `cli.go` 自研 `routerDoc` 与 `dream.go` `dreamPrompt` 中融入正向自包含规范（外部/异步/定时回复首句先锚定「谁/在哪/为什么」，`spawn` brief、`timer` 文本与 Dream 沉淀的笔记/技能在新会话可独立执行）；**跳过**上游 Notebook `--topic` 分类规范。 |
| **P2** | **异步 Worker 生命周期代际围栏与 `Stop` 失败回滚** | `6f3c0253`、`42ded558` | 局部采纳（纯原生引擎） | 新增 `worker_lifecycle.go`（`workerRef`、`workerStopAttempt`）并在 `store.go` 增加 `Worker.Generation`；为 `worker_error.go` 异步重试、`worker_gc.go` 活跃追踪、`engine_poll.go` 与 `task_runtime_engine.go` 引擎状态回调补齐代际/会话围栏，防旧代异步结果覆盖新代；`superStop` 延迟到引擎关闭确认后再清理重试/订阅/队列，关闭失败时回滚保留恢复路径；补齐 `worker_lifecycle_test.go` `-race` 单测。 |

### 2026-12-11 精选采纳（上游 2026-12-10）

- `e76819a`：CLI 和节点本地 Web 转发直连已配置的 Hub。CLI 保留 JSON 与纯文本错误，HTML 网关错误只显示 HTTP 状态和排查提示。GitHub 和飞书使用原有传输。
- `907982b`、`005e068`：Hub 按注册的 HTTP 方法与路由授权。主 token 和配对浏览器可操作全部所有者接口，包括设置、配对、设备、主脑管理、全局记忆与技能。节点本地 UI 沿用浏览器独立配对。

| 调用方 | 本分支保留的路径与约束 |
| --- | --- |
| 节点 daemon | `GET /api/node/connect` 验证机器 token 后建立 yamux 隧道。保活、Router/技能同步、任务 start/deliver/回执和 pane-context 通过原隧道。 |
| 节点 Worker | `/api/super/` 下的 report（含产物）、list、eval、ledger/events、ledger/rework、tasks/{task}/accept 或 rework、project-memory/propose、search、show。汇报核对最终 attempt 归属。台账写入限本机 attempt 或分派到本机的独立评审。项目记忆沿用项目与 attempt 校验。 |
| 主脑 CLI | Hub 本机使用主 token。远端活动主脑使用随 router 目录下发的机器绑定专用凭据操作 spawn、reply、send（含 OPTIONS 和 sends 回执）、subscribe、stop、answer、show、timer、exec 和台账。项目记忆审批延用独立 review grant。普通机器 token 无主脑控制权。 |
| 所有者 Web / CLI | 可读写全局设置和路由模型、配对和设备管理、记忆、技能、人工审批和主脑管理。未认证的受保护请求返回 401；已认证的机器访问所有者接口返回 403。 |

#### P2 批次（五项单点移植）

| 能力 | 本地提交 | 采纳范围 |
| --- | --- | --- |
| 启动错误与登录误报收敛 | `5de4b93e` | 识别终端实际启动错误与登录提示，过滤示例文本、代码块和已恢复的冷启动噪声。 |
| 历史 `--re` 归属防串台 | `37858f44` | 将历史引用归到 Worker 前，核对当前轮次的汇报来源、attempt 和原消息或主题。证据不足时保留原消息引用。 |
| 受控升级投递排空与恢复 | `281a0cc9` | 升级前等待在途投递完成，将活动轮次与待投递触发器一起持久化。恢复后优先处理原队列。 |
| 快照与记忆面板按需加载 | `f423638d`、`2783294b` | 快照可只返回已结束 Worker 的索引，打开时再取详情。记忆面板先取文件元数据，按需读取正文，ETag 命中时返回 304。 |
| 主对话选段引用与草稿保护 | `2ad25ad2`、`2783294b` | 选段随原消息 ID 保存，最多 300 个 Unicode 码点。切换页面或 SSE 重绘后保留选段和草稿，发送成功后清空。 |

### 2026-12-05 精选采纳

自研起点为 `b48f1c4`。本轮按日报截止提交比对，范围止于 `4833056`。

| 能力 | 上游参考 | 本地提交 | 采纳范围 |
| --- | --- | --- | --- |
| 待确认引用方向 | `e8f0493` | `7a4d176` | 从被引用项向祖先匹配。直接回答、主题匹配、五分钟退场沿用现有逻辑。 |
| 飞书卡片 | `f5ce995` | `de90abf` | 单卡只显示有区分度的 Worker 标签，批量显示计数，正文和推送摘要各自保留。 |
| 原生 CLI 错误 | `e8f0493`、`3b93573`、`b6c37a9` | `efb4933`、`d320a27`、`65fb383` | 识别 Codex/Agy 登录超时和过期。Codex 启动时返回重登提示，运行时识别完整的上下文上限和重试耗尽行以及当前会话轮次中已写完的 rollout 记录。覆盖两次轮询之间已经结束的短轮次。 |
| 启动、审批、结束历史 | `4250fd8`、`7e86e3d`、`2495814`、`701f873` | `195693e`、`bb46364`、`c8de839` | 助手等待结构化记录时抑制原始终端日志，实时菜单复用审批接口的识别条件。已结束历史中无输出的工具显示中性终态，兼容正常空输出。 |
| 长轮次、分页终态 | `2cff48b` | `bb46364` | 最多回看 240 条消息以保留起始用户消息。窗格消失返回 `pane_agent_gone`，前端按会话停止重试。 |
| 主对话归属与附件 | `fab43c9`、`e838971`、`b6c37a9` | `c8de839` | 只对本轮已投递的主对话消息展示回复进度。附件按路径去重，人类引用摘要清理本地路径。侧栏跟单继续使用已有持久状态。 |
| 远距离消息定位 | `22bff77` | `c721559`、`de93aa3` | 按线程及消息序号索引定位，单请求取目标前后窗口，可前后翻页、回到最新及打开引用深链。 |

本轮跳过地区 400 静默重试、Claude 自动 Enter、Bridge 标题清洗、插件 `detect_as`、裸 Worker 名称链接、静默结束提示与动效。自研附件回复回执已只显示状态，沿用现有布局。Safari/iPad 专用补丁缺少本地复现。保留 Alpine Slate 和零构建拼装，继续排除 Web Terminal、飞书双向 WS、主脑配额自动降级、上游抽屉、Notebook/Pins、Pals、插件、第三方 Bridge、全量 i18n 和重型 vendor。

### 代码边界约定
- **Windows 原生隔离层**：所有 Win32 API、Named Pipe、`LockFileEx`、`taskkill /T /F`、注册表代理、路径归一化严格收口在 `platform_windows.go`、`paths.go`、`daemon.go`、`birth_windows.go`。
- **核心编排层平台无关**：`super*.go`、`worker_*.go`、`background.go`、`session_guard.go`、`smart_pending.go`、`dup_opts.go` 保持纯 Go 平台无关，降低后续对比上游 diff 成本。
- **前端零构建零 Vendor**：模块化源码存于 `web/js/*.js` 与 `web/css/*.css`，由 `web/bundle.go` 在内存中虚拟拼装为 `/app.js` 与 `/app.css`，不引入任何构建链或重型第三方库。

---

## 2. 已移植 / 已收口清单

| 模块 / 能力 | 上游参考 | 状态 | 本地 Commit | Win 适配与自研备注 |
| :--- | :--- | :--- | :--- | :--- |
| **会话扫描与锁竞争优化（Agy 锁外扫描 + Codex 日期剪枝）** | `ac78e8f`（局部采纳；跳过 deliver 基线独立超时拆分、Claude 专用缓存及 macOS TCC guard） | 已移植 | `perf(scan): unlock agy transcript claiming and prune codex date scan` | `session_guard.go` 新增 `claimedSnapshot`/`takeClaimedSnapshot`/`claimBestCandidate`（基于 `normGuardPath` 兼容 Windows 大小写/分隔符/UNC），`agy.go` `guessAgy()` 将 `agyWorkspaces` 查询与文件 stat 移出 `claimed.Lock()` 并按 `index` 扫描、短锁复核认领；`worker_liveness.go` `claimedTranscriptForPane()` 将 `isFile` 移出锁外；`external.go` 新增 `walkCodexRolloutsRecent()` 按 `YYYY/MM/DD` 逆序日期目录剪枝（含 24h UTC 跨天缓冲），完整保留显式 ID 查找、Windows 路径兼容、原生 State DB 查询与跨节点排除规则；顺手在 `models.go` `agyModelsCommand()` 补齐 `AGY_CLI_DISABLE_AUTO_UPDATE=true` 消除 Win 后台拉取模型闪黑窗。 |
| **主对话防跳、长 `--opt` 换行与 Worker 历史上翻锚定/长路径换行** | `e50c510`、`dbf5d0d`、`a4ed7db`、`414b107`、`a3ac425`（跳过 Ink Feather / 骨架屏 / 入场动画 / Pals） | 已移植 | `fix(web): stabilize chat and worker scroll anchoring and wrap long options and paths` | 主对话 `renderSuper()`/`loadOlder()` 引入 `[data-id]` 可见消息锚定、上翻手势立即取消底部对齐 rAF 与超一屏长回复顶对齐（完整保留 `de08d54` `--opt` 输入框焦点与中文 IME 保护）；`.reply-opt` 支持窄屏多行换行与 `18px` 圆角；Worker 会话引入内容无关下标的 `data-anchor-key` 读写分批锚定、有界异步重对齐与同会话重连保留 `_older`；工具卡展开命令、代码块/行内路径及 `.termcard` 启用 `overflow-wrap: anywhere` 适配 Windows 长路径。 |
| **对话复制纯文本格式化（表格 / metrics / steps）** | `f89a210` | 已移植 | `832dc22` | 主对话消息 `[data-copy]` 对 Collie 回复调用 `markdownToChatPlainText()`，按列数/文本宽度将 Markdown 表格、fenced `metrics`/`steps` 转为整洁纯文本（兼顾全角 `｜`）；代码块 `[data-copy-code]`、公式 `[data-copy-tex]`、用户原文及 `#fv-copy`/`#rv-copy` 文件预览复制保持原文不变。 |
| **Antigravity 长回复与历史翻页** | `fb1b88a` | 已移植 | `fix(agy): follow complete transcripts and keep paging cursors on their source` | 按已落盘的完整 JSONL 行数判断追平，切换后刷新会话与翻页游标。分页始终在生成游标的文件上计算并读取字节窗口。 |
| **Worker 启动失败回收空工作区** | `704e256` | 已移植 | `fix(worker): reclaim empty workspaces after confirmed launch rejection` | 仅回收本次创建、已核实为空壳的工作区。按节点、pane 和会话复核同名绑定，启动被明确拒绝时保留原绑定，超时及等待授权时保留新工作区。 |
| **大视频原件流式下载** | `3c55fbc` (`v0.3.35` / PR #13) | 已移植 (P5) | `feat(files): stream original video downloads through the hub` | MP4、MOV、WebM、M4V 普通文件可超过 100 MiB。文件侧栏仅读元数据，原件由浏览器原生下载；指定节点和 Hub 自动查找均支持流式转发。 |
| **侧栏批量发现 Codex 进程** | `f4ac7a0` (`v0.2.82`) | 已移植 (P4) | `perf(external): index Codex rollouts once per discovery pass` | 每轮扫描一次 rollout，按工作目录索引最新记录。Windows 兼容大小写、分隔符和 UNC 路径。沿用上游同目录匹配规则，每个进程独立校验启动前 5 秒的修改时间下限。 |
| **独立 Antigravity CLI 历史会话发现与续接** | `6ddde76` (`v0.2.85`) | 已移植 (P3) | `feat(agy): discover and resume standalone CLI history on its owning node` | 以 transcript 修改时间筛选最近 7 天、最多 20 条，按节点和原始会话 ID 去重。原节点复核工作目录及原生 .db/.pb 数据后才允许续接，支持 Windows 盘符和本机 file URI。复用原有 pane 会话绑定，保留 `3430995` 的免桌面配额和上下文读数。 |
| **命名 SSE `ping` 心跳 + 前台/静默假在线自动恢复** | `5eb412c` (`v0.3.33`，仅 SSE 心跳与前端重连部分) | 已移植 (P2) | `fix(sse): emit named ping heartbeat and recover stale foreground streams` | `server.go` 的 `sseWriter.comment()` 改为发送命名 `event: ping\ndata: {}\n\n`（覆盖全部 SSE 端点）；`web/js/00-core-api-auth.js` 追踪最后一次 SSE 活动时间（含 `ping`/`super`/`state`/`onopen`），通过 15s watchdog（35s 静默判定假在线）以及 `visibilitychange`/`pageshow`/`focus`/`online` 主动安全关闭旧连接并重建单一 `EventSource`（带 3s 节流与 500ms 突发合并防并发重复连接），恢复后防重入补齐 `/api/super` + `/api/state` 快照，完整兼容 `de1d819` 发送回执与 `de08d54` `--opt` 行内输入焦点/中文 IME 保护。 |
| **运行中 Worker 连续缺席判定与无名 pane 核对** | `e1fd1c8` (`v0.3.33`，仅 Worker 生命周期部分) | 已移植 (P1) | `e6d66d7` | 保留 `49fd27f` 的首轮保护；只统计所属节点成功返回的快照，连续 3 次缺席才通知退出，找回即清零。按含机器后缀的 pane ID 核对归属、agent、workspace、会话与 Windows 路径；只有目录等弱证据时保留待发消息。显式停止与休眠 GC 走原有独立流程。 |
| **零构建前端虚拟合并** | `web/bundle.go`、`web/embed.go` (`v0.3.35`) | 已完成 (Phase 0) | `eb5d0ab` | 拆分为 7 个 JS + 6 个 CSS 语义模块，保留 Alpine Slate 风格与 `scripts/check-web.mjs` 冒烟测试，无 `vendor/` 与 `avatars/` |
| **配额采集超时分层与失败保底缓存** | `quota.go` 采集调度思想 (`v0.3.35`) | 已完成 (Phase 0) | `9300745` | 与自研 `RetrieveUserQuotaSummary` 共享配额池合并收口；`agy` 40s / `codex` 35s / `claude` 15s；瞬态失败保留 2h 内 `stale` 快照不刷白；Windows `codex app-server` 超时经 `stopProcess` (`taskkill /T /F`) 清理防孤儿进程 |
| **Codex 主脑启动就绪校验 + 退役 Gemini CLI** | 自研 (`fe91135`) | 已完成 (Phase 0) | `df02518` | `brain_start.go` 启动就绪检查；聚焦 Claude Code / Codex / Antigravity 三大主力 |
| **主脑抗噪 + 人类优先队列 + 瞬态 Cancel 静默快重试** | `background.go`、`super_loop.go`、`super_router.go` (`v0.3.35`) | 已完成 (Phase 1A) | `f44273f` | `bottomNonEmptyLines` 兼容 Windows `\r\n` 行尾与边框；`routerBatchForDelivery` 保证人类 `chat:main` 优先（带 3 分钟防饥饿）；Router 瞬态 cancel 走 2s→5s 静默快重试不刷屏 |
| **Worker 稳定性三件套（API 退避重试 / 存活校验与 `agent_name_taken` 重绑 / 空闲无损休眠 GC）** | `worker_error.go`、`worker_liveness.go`、`worker_gc.go` (`v0.3.35`) | 已完成 (Phase 1A) | `c0eaf79` | `worker_error.go` 联动自研 `isAgentUnusableForDispatch` 配额健康度（硬配额错误直接失败不重试）；`worker_liveness.go` 补齐 `cmd`/`powershell`/`pwsh` `.exe`、`PS C:\...>` / `C:\...>` 裸壳识别与 `samePath()` 路径比对；`worker_gc.go` 通过 herdr Named Pipe 无弹窗关闭空闲 workspace 并保留 session 随时可 `--resume` |
| **Session Guard 跨节点防串线 + Agy 汇报尾流 Drain** | `session_guard.go`、`agy.go`、`chat.go`、`superapi.go` (`v0.3.35`) | 已完成 (Phase 1A) | `c2e96db` | 显式绑定 pane ↔ session ID 并通过 `POST /api/node/pane-context` 同步跨节点排除表；`normGuardPath()` 经 `winClean()` + 大小写不敏感归一化 Windows 路径；`superStop` 对刚汇报的 `agy` Worker 执行 `waitForPostReportDrain` 防长回复被 `Esc` 截断 |
| **Smart Pending 自动退场 + 重复 `--opt` 覆盖 + 飞书卡片层级升级** | `smart_pending.go`、`dup_opts.go`、`lark.go`、`feishu_card_sanitize.go` (`v0.3.35`) | 已完成 (Phase 1A) | `4b9acd6` | 引用回复直关卡片、5 分钟内紧邻未引用回复柔和退场（`receded`，仍可点）、重复同类 `--opt` 自动 `superseded` 并链式压缩；`lark.go` 去冗余 `Collie · ` 前缀、主题提权标题、首句/Worker 作副标题并剥离裸 IPv6；外部来源免 75s Web 活跃抑制；保持 `lark-cli` 单向推送（含 Windows `hideCmd`）零新增 Go 依赖 |
| **前端原生 Rich Blocks + Router 提示词升级** | `web/js/19-markdown-visuals.js`、`web/css/06-rich-rendering-motion.css`、`cli.go` (`v0.3.35`) | 已完成 (Phase 1B) | `37122f3` | 纯原生 JS/CSS 写入 `web/js/05-agent-conversation-files.js`、`web/css/00-tokens-layout.css`、`web/css/01-conversation-composer.css`：支持 fenced `steps` 流程时间轴、`metrics` 指标条、GitHub 5 级 Callout（`NOTE/TIP/IMPORTANT/WARNING/CAUTION`）与安全白名单 `<details><summary>` 折叠块；同步升级 `routerDoc` 提示词；零重型第三方 vendor（不引 mermaid/katex/xterm） |
| **对话框派活卡片展开/收起交互** | `web/js/04-collie-chat.js`、`web/css/01-conversation-composer.css` (`v0.3.35`) | 已完成 (Phase 1B) | `830ecbd` | 对话流派活（`spawn`）与长轨迹事件默认单行收起，补齐 `展开/收起` 按钮与内联 `.ev-detail` 元信息/任务摘要面板，点击 `会话 →` 直达会话不冲突，保持 Alpine Slate 轨迹轴整洁不刷屏 |
| **`--opt` 选项胶囊 + 自由输入 + `smart_pending` / `dup_opts` 交互收口** | `web/js/04-collie-chat.js`、`web/css/06-rich-rendering-motion.css` (`v0.3.35`) | 已完成 (Phase 1B) | `1168e17` | 底部清晰一键选项胶囊 + 内联「补充一句」自由输入框 + 可展开 `<details class="reply-receipt">` 决策回执；完整对接 Phase 1A `receded` 柔和退场（仍可点）、`superseded` 自动收起与「查看新提问 →」直跳、以及多条待确认 `全部略过`（`POST /api/super/dismiss-all`） |

---

## 3. 计划移植清单（Phase 2+）

| 阶段 | 模块 / 能力 | 上游参考文件 | 关键 Win 适配点 |
| :---: | :--- | :--- | :--- |
| **Phase 2** | **Windows 原生实测切回主力 + 定期巡检** | `scripts/check-upstream.sh` | Windows 编译运行实测验收，按需挂周期巡检 |
| **Phase 3** | **移动端防抖 / 大视频直下** | `files.go`、局部 CSS | 保持 Alpine Slate 视觉克制，按需摘取 |

---

## 4. 永久忽略红线清单（坚决不搬）

| 忽略模块 | 典型文件 / 依赖 | 永久忽略原因 |
| :--- | :--- | :--- |
| **网页终端（Web Terminal）** | `xterm.js`、`xterm.css`、终端 Tab/PTY UI | 用户已明确删除网页终端功能，保持纯粹的对话 + 产物 + 文件控制台 |
| **飞书双向 WS 长连接** | `feishu_ws.go`、`oapi-sdk-go/v3` | 飞书通知保持轻量 `lark-cli` 单向推送，不引入 5,400+ 行 WS 状态机与外部 SDK |
| **Router 主脑自动配额降级** | `router_fallback.go` | 主脑配额切换坚持由用户手动切换，不自动静默更换主脑模型 |
| **Pals 跨用户社交互联** | `peer*.go`、`08-peers.js` | 单人工具台不需要跨用户好友互发/名片/头像同步 |
| **本地插件生态与反向代理** | `local_plugins*.go`、`agent_plugin.go`、`cli_plugin.go` | 自研仓库直接改 Go 代码更简单、更可控 |
| **多引擎第三方 Bridge / Gemini CLI** | `acp_bridge.go`、`cursor_bridge.go`、`doubao_bridge.go`、`omp_bridge.go`、`pi_rpc_bridge.go` | 已退役 Gemini CLI，聚焦 Claude Code / Codex / Antigravity 三大主力 |
| **全量 i18n 与重型前端 Vendor** | `i18n.js`、`web/vendor/*`（`katex`、`mermaid`、`xterm`） | 个人中文界面零构建极简路线，保留自研 `math.js` / `highlight.js` |
| **全家桶产品化模块** | `gitforge*.go`、`okr.go`、`notebook.go`、`briefing.go`、`identity*.go`、`custom_css.go` | 防止极简编码总控台膨胀为臃肿全家桶 |
| **非 Windows 专属模块** | `tcc_guard.go`、`external_tmux.go`、`doubao_term_*` | macOS TCC / Unix tmux 专属，原生控 Win 架构不需要 |
