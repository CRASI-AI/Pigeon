# Pigeon Wave 7 结束后架构红队复审

**复审基线**　`a4aed7f` · `v0.7-wave7`  
**复审性质**　严格只读、源码级对抗性审计  
**总体裁决**　**B+，7.8 / 10，建议冻结大规模架构重构，先完成一轮针对性的安全与一致性收尾。**

我核实了本地 `HEAD`、`develop`、`main` 和 `v0.7-wave7` 均指向 `a4aed7fa69e6e205b83aa26136099f2c2d60ef8d`，工作区干净。

历史基线有一处需要校正。两份复审文档在 `f088edd` 的 Git 树中尚不存在，实际由 `41d58bc` 归档，此后到本次基线没有变化。我先完整阅读了归档的[原架构复审报告](docs/wave7-architecture-review/02-reviewer-report.md)和[校准后的路线图](docs/wave7-architecture-review/00-summary-and-roadmap.md)，随后以 `f088edd` 源码作为历史行为对照。

---

# 一、总体裁决与新评分

## 1.1 最重要的判断

Wave 7 确实改善了架构，尤其是引擎中立性、执行冲突仲裁、客户端发送意图冻结、观察决策复用和代码可测试性。

但我不会给 Wave 7 签署「原 P0 全部闭环」的验收结论。

本轮发现的三个最值得警惕的事实是：

- **急停已经提交，旧执行仍可能启动一个新的子进程。**
- **旧配对发起的多图上传，可能把后续图片发送到重新配对后的另一台服务端。**
- **新续租实现虽然修好了 fence 重新授予，却丢失了旧实现对活跃会话和 turn 的校验。**

此外，我确认了一个可以明确归因于 Wave 7 的观察器行为回归，以及两条独立于事件版本投影的 Swift 状态回退路径。

这些问题足以限制本次评分的提升幅度。

## 1.2 三问验收

| 验收问题 | 裁决 | 核心依据 |
|---|---|---|
| 新接入第五家引擎，能否保持 `internal/core`、`internal/store` 零修改？ | **是** | 现有引擎所需的通用执行、会话、审批、附件、租约契约已足够。注册、发现、观察、额度、遥测均可在领域内核之外扩展。前提是第五家引擎符合现有通用协议。 |
| 修复一个发送、并发或滚动 Bug，能否通过小范围纯函数或状态机测试精准复现？ | **部分是** | `ComposerIntent`、`decideObservation`、刷新仲裁和滚动计划已有良好测试切入点。跨 HTTP 请求、配对切换、Runner 启动、真实滚动执行仍有大量行为留在外围编排中。 |
| 修改推送、额度或遥测，能否机械证明不会影响审批、急停和执行授权？ | **否** | Go 的包依赖隔离有明显改善，但 Swift 共享 HTTP 会话允许额度重试取消急停请求，Go 的 Provider panic 也仍可能终止整个 daemon。现有 archguard 无法证明这些运行时隔离性质。 |

第三问是本轮最明确的否决项。

## 1.3 原六组 P0 闭环矩阵

| 攻击面 | 本次裁决 | 剩余风险 |
|---|---|---|
| 执行生命周期 | 🟠 部分闭环 | 启动前取消、失效会话续租、终态跨代回写 |
| 外部观察与本机所有权 | 🔴 未完全闭环 | 首次轮询吞回复、水位乱序、临时 idle |
| Swift 发送意图 | 🟠 部分闭环 | 跨配对发送、异步图片来源、同文本新意图 |
| 双设备 `mission_rev` | 🟠 部分闭环 | 服务端主要路径已闭环，客户端回执和快照仍可回退 |
| 遥测与引擎能力 | 🟠 部分闭环 | UUID 主路径已修复，自定义 ref、能力实际装配仍有分歧 |
| archguard | 🟠 部分闭环 | 依赖检查增强，行为证明和文本匹配仍有盲区 |

## 1.4 评分

| 维度 | Wave 7 前 | Wave 7 后 | 评价 |
|---|---:|---:|---|
| 领域边界与引擎中立 | 8.5 | 9.0 | 静态注册表与依赖方向改善明显 |
| 执行生命周期与授权完整性 | 7.0 | 7.1 | 修复关键竞态，仍有跨阶段授权缺口 |
| 观察与跨端一致性 | 7.0 | 7.3 | 统一规则有效，异步提交顺序尚未统一 |
| Swift 状态治理与可维护性 | 6.5 | 7.7 | 发送和刷新状态机有实际价值 |
| 模块化与变更可定位性 | 7.5 | 8.6 | 大文件拆分总体成功 |
| 架构守卫与契约验证 | 7.5 | 8.0 | 共享样本和 AST 守卫进步明显 |
| 隐私与运行时故障隔离 | 8.0 | 7.2 | 跨配对、共享传输和进程生命周期仍有严重风险 |
| **综合判断** | **7.5** | **7.8** | **B+，提升 0.3 分** |

这是架构审计的主观综合评分，未使用压测结果或线上故障率加权。安全维度扣分包含本次新发现的历史遗留风险，不能全部归因于 Wave 7 新增代码。

---

# 二、新发现及未完全闭合的问题

以下路径中，`core/`、`adapter/`、`observer/` 等均相对于 `internal/`。Swift 的 `State/`、`UI/`、`Models/`、`Transport/` 均相对于 [PigeonKit 源码目录](apple/Packages/PigeonKit/Sources/PigeonKit)。

反例时序均由现有源码推导。我将能够直接证明的代码行为与依赖调度、网络或设备条件才能出现的后果分别说明。

## P0 — 建议在继续扩展执行能力前修复

### P0-01　Stop 成功返回之后，旧 Runner 仍可能启动子进程

**性质：原执行生命周期问题残留。**

源码依据：

- [adapter/execute.go:92–167](internal/adapter/execute.go#L92)
- [adapter/adapter.go:193–207](internal/adapter/adapter.go#L193)
- [adapter/adapter.go:257–287](internal/adapter/adapter.go#L257)
- `adapter/codex.go:106–121`
- `adapter/agy.go:175–194`
- `adapter/dsh.go:165–172`
- `adapter/mcode.go:104–108`

反例时序：

1. 旧任务通过 `BeginExecution`，取得写租约。
2. 在 `announceProgress`、补充兄弟会话上下文或 Runner 参数准备过程中暂停。
3. 另一设备执行 Stop，事务提交，`CancelAll` 找到该 handle。
4. `runControl.stop()` 取消 context。由于子进程尚未创建，`terminate` 仍为空。
5. Stop 返回成功。
6. 原执行恢复，继续进入 `runSafely`。
7. Runner 使用 `exec.Command`，`startManagedCommand` 调用 `cmd.Start()`。
8. 进程创建后才注册终止函数、启动 context 监听。

已经取消的 context 不会自动阻止这里的 `exec.Command` 启动。

**结论：旧 operation 的 epoch 校验保护了进入 `BeginExecution` 之前的窗口，尚未保护取得执行许可之后、创建进程之前的窗口。**

后续 SIGTERM 可以缩短存活时间，但无法保证子进程没有执行任何写操作。

另有一个历史残留。`adapter/adapter.go:292–316` 使用主进程的 `done` 结束五秒 SIGKILL 兜底。如果主进程先退出，某个脱离标准流、忽略 SIGTERM 的同进程组后代仍可能存活。实际 CLI 是否产生这种后代有待验证。

**最小修复**

在现有 `runControl` 内增加取消锁存状态，让进程启动及终止句柄登记与取消共享一个明确的仲裁点。执行许可在真正启动前再次校验。不要在 `Manager.mu` 或 SQLite 事务中等待整个 Runner。

验收应直接观察子进程启动次数，覆盖 `BeginExecution` 成功后、`cmd.Start()` 之前发生急停的时序。

---

### P0-02　急停持久化失败时，fail-closed 没有覆盖实际执行入口

**性质：历史遗留，Wave 7 的独立 Stop hook 尚未覆盖失败路径。**

源码依据：

- `api/server.go:895–911`
- `uds/server.go:311–319`
- [core/control.go:122–133](internal/core/control.go#L122)
- `core/hub.go:591–594`
- `core/dispatch_cmd.go:232–240`
- `core/execution_lifecycle.go:45–52`
- `core/lease.go:146–169`
- `core/commands.go:487–492,528`

正确路径中，Stop 提交后独立调用 `fireStopHook()`，重复 Stop 也会通知执行器。这一修改成立。

失败路径却存在另一套行为。

1. Stop 请求进入 Hub。
2. HTTP 调用方断开、context 被取消，或者数据库写入失败。
3. `h.st.Write` 返回错误。
4. `failClosed.Store(true)` 执行。
5. 方法提前返回，未调用 `fireStopHook()`。
6. 数据库中的 `ctrl.Stopped` 仍可能为 `false`。
7. 已运行任务继续执行，设备派发、执行准入及续租仍然依据数据库状态做判断。

我全仓检查了 `failClosed` 读写位置。当前主要读取点位于 capability 预鉴权和管理授权路径，设备派发与租约续订并未统一读取这个锁存器。

更隐蔽的是，`commandRearm` 即使走命令回放分支，也可能在事务返回后执行 `failClosed.Store(false)`。

**最小修复**

- 收到已鉴权 Stop 后，立即锁存本机禁止新执行状态，并通知现存任务取消。
- 使用独立、有截止时间的 context 持久化 Stop。
- 将执行准入、设备写命令、租约取得及续订纳入同一停止判断。
- 仅允许针对当前停止代际的有效 Rearm 清除锁存状态。

这个问题直接影响急停承诺，优先级高于任何进一步的模块拆分。

---

### P0-03　续租不再验证会话仍然拥有该 turn

**性质：确认存在 Wave 7 行为回归。**

源码依据：

- `f088edd:internal/adapter/manager.go:770–781`
- [core/lease.go:41–69,85–89](internal/core/lease.go#L41)
- [core/lease.go:146–181](internal/core/lease.go#L146)
- `core/commands.go:256–278,375–384`
- `store/queries_session_msg.go:52–55`

旧实现通过 Acquire 续租，有错误重新授予 fence 的问题。同时，Acquire 会调用 `leaseSession`，检查：

- Session 仍处于 Active。
- `ActiveTurnID` 与请求匹配。
- 对应 Run 仍为 active。

新实现 `RenewLease` 正确校验了租约记录本身的 owner、turn、fence、epoch、状态和过期时间，但没有重新校验上述会话及 Run 的活跃性。

反例：

1. Session S、Turn T 持有写租约 F。
2. 设备 B 使用最新议题版本执行解绑，或重新绑定同一 native ref。
3. `DeactivateSlotSessions` 使旧 Session 失活。重绑还可能复用原 Session 并清空 `RunID` 和 `ActiveTurnID`。
4. 旧执行的续租 goroutine 仍携带 S、T、F。
5. 租约表尚未被修改，因此全部新续租条件成立。
6. 旧执行继续延长租约。

Session 查询在这里主要用于获取事件所属的 Mission，没有把活跃性作为续租条件。

这已经足以说明租约所有权与执行会话所有权可能分离。尚不能仅凭这条路径认定已经发生两个本机 writer 同时写入。

**最小修复**

在活跃本机 turn 存在时拒绝重新绑定和解绑，或执行受控取消并等待退出。在 `RenewLease` 中恢复会话、turn、Run 的有效性检查，同时处理执行正常提交终态后清空 turn 的收尾顺序。

保留本次新增的 `expectedFence`，不要退回 Acquire 续租。

---

### P0-04　审批固定了任务内容，却没有固定实际执行目录

**性质：既有授权边界缺口，客户端意图冻结后仍然存在。**

源码依据：

- `protocol/workspace.go:236–255`
- [core/dispatch_cmd.go:309–343](internal/core/dispatch_cmd.go#L309)
- `core/dispatch_cmd.go:474–514,565–579`
- `core/workspace.go:205–245`
- `core/execution_lifecycle.go:149–157`
- `adapter/execute.go:34–43,156–167`
- `State/PigeonStore.swift:1754–1786`

反例：

1. 工作区 `project` 当前指向目录 A。
2. 用户发起 `elevated_once`，生成审批提案。
3. 审批 subject 固定了 prompt、permission、native ref、模型和附件等字段。
4. 另一设备将同一个 workspace key 改绑到目录 B。
5. 原审批仍然可以通过，或在审批通过后、异步 dispatch hook 运行前完成改绑。
6. Runner 根据 workspace key 重新读取当前绑定，获得 B。
7. 在 B 中启动原本针对 A 审批的任务。

这里的关键点是，工作区修改拥有独立 revision，原审批没有保存工作区授权范围指纹。

`BeginExecution` 也只确认绑定存在。

Swift 端同样存在对应窗口，`ComposerIntent` 冻结发送参数后，`dispatchTask` 在上传完成时重新读取工作区绑定。

交接提案和提权重试共享这一类风险。

**最小修复**

为执行意图保存规范化工作区范围的摘要，至少覆盖 primary path、extra paths 和影响执行的 provider hints。审批 subject、消费和执行准入共同使用该摘要。发生变化时明确要求重新确认。

同时让 Runner 使用已经校验的绑定快照。

无需把宿主机路径直接加入公开的 `DispatchJob`。

---

### P0-05　重新配对后，旧任务可能将未上传的图片发送到新服务端

**性质：本轮最严重的客户端隐私发现。**

源码依据：

- [UI/MissionComposerView.swift:32–52](apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionComposerView.swift#L32)
- `UI/MissionComposerView.swift:1261–1298`
- `UI/MissionChatView.swift:433–461`
- `UI/PigeonRootView.swift:25–41,239–250`
- `State/PigeonStore.swift:435–481,494–533,1977–2004,2224–2231`
- `Transport/PigeonHTTPClient.swift:321–331,463–489`
- `api/server.go:745–751`

反例：

1. 用户连接服务端 A，在议题 M 发送两张图片。
2. 第一张已经开始上传，网络响应暂时挂起。
3. 用户进入设置，解除配对，重新连接服务端 B。
4. Store 修改共享 HTTP client 的 `baseURL`、`bearerToken`。
5. 原聊天视图退出，独立的发送 `Task` 仍然持有旧 tracker 和发送意图。
6. 第一张上传成功返回。
7. tracker 检查的仍是原来的 `submissionID + missionID`，它没有配对身份。
8. 第二张调用 `store.uploadAttachment`，通过 B 当前的在线和控制状态检查。
9. HTTP client 根据 B 的地址和凭据创建新请求。

尤其需要注意，服务端附件入口先读取完整请求体，再调用 Hub 检查议题。

**即使 A 和 B 不存在相同的议题 ID，图片字节仍有可能已经发送给 B。**

这条路径是否实际完成上传，取决于网络响应和视图生命周期。源码中缺失配对隔离这一事实可以确定。

同一类问题还影响普通请求的错误处理。旧配对 A 的迟到 401 可以在 `PigeonStore.swift:1223–1260` 清除新配对 B 的凭据，迟到的成功回执则可能写入 B 的内存状态。

**最小修复**

引入独立于 WS `generation` 的 `pairingEpoch`。

发送意图、上传、命令、读取以及 APNs Token 注册请求都捕获所属配对代际。在每次发起下一步网络请求之前，以及处理成功、失败、401 之前进行校验。

解除配对和重新配对时使旧代际失效，并取消该代际的在途任务。

这是一个范围很小、收益很大的状态所有权修复。

---

### P0-06　额度和遥测请求的重试可以连带取消急停或审批

**性质：历史传输层耦合，本次复审确认其直接破坏第三问验收。**

源码依据：

- `State/PigeonStore.swift:98,1484,1506,2077–2101`
- [Transport/PigeonHTTPClient.swift:184–209](apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift#L184)
- `Transport/PigeonHTTPClient.swift:276–294,341–373,429–433,491–514`

默认 HTTP client 自己管理 `URLSession`。

遇到可重试的网络异常时，会调用：

```swift
resetConnections()
```

而 `resetConnections()` 最终执行：

```swift
previous.invalidateAndCancel()
```

这个操作的影响范围覆盖共享会话。

反例：

1. 全局额度刷新和 `/v0/stop` 同时在途。
2. 额度 GET 遇到 transient network error。
3. 自动重试逻辑重建 Session，并取消旧 Session。
4. 在途 Stop 也被取消。
5. Stop 请求可能尚未送到服务端，也可能已经提交但客户端未收到回执。
6. `.cancelled` 被直接转换为 `CancellationError`。

结合 P0-02，甚至存在取消传播到服务端请求 context 的可能。

**最小修复**

为控制命令提供独立传输会话。普通 GET 的单请求重试不要取消整组在途请求。

对于 Stop 和审批，遇到结果未知的网络错误时，通过幂等操作记录和权威状态确认最终结果。

这项隔离无需重写 HTTP client。

---

## P1 — 高收益一致性及运行可靠性修复

### P1-01　首次 poll 抢在绑定回填前运行，可能永久吞掉已有定稿

**性质：确认存在 Wave 7 回归。**

源码依据：

- `f088edd:internal/observer/observer.go:272–300`
- [observer/observer.go:70–103](internal/observer/observer.go#L70)
- `observer/observer.go:247–328`
- `api/server.go:855–869`

旧版手动同步遇到可发布定稿时，会调用 Hub 的持久去重逻辑。

新版统一决策存在如下交错：

| 时刻 | 操作 | 结果 |
|---|---|---|
| T1 | 绑定已有外部会话 | 外部存在定稿 W |
| T2 | 后台 poll 先运行 | 首次观察，建立 baseline W，不发布 |
| T3 | 绑定后的 `SyncMissionNow` 运行 | W 等于 baseline，直接返回 |
| T4 | 用户再次手动同步 | 仍然相等，继续跳过 |

这条回复可能始终没有进入群聊，直至水位变化或基线被重置。

类似情况也可能发生在首次观察时只有 watermark、回复尚未完成，而之后定稿沿用同一个 watermark 的 Provider 上。

**最小修复**

区分「首次见过的历史位置」和「已经持久发布或被本机最终答复确认的位置」。明确手动同步允许查询持久去重结果，不能仅凭内存 baseline 相等跳过。

已有 `observer_test.go:769–771,1036–1045,1397–1433` 所覆盖的顺序不足以排除此反例。

---

### P1-02　统一了观察决策，但没有统一同一会话的提交顺序

源码依据：

- `observer/observer.go:247–285,323–326,398–425`
- `core/observer.go:235–245,270–306,385–396`
- `observer/providers.go:197`

存在两种独立问题。

**第一种，旧水位覆盖新水位。**

poll 取得 W1 并暂停，手动同步取得 W2、发布并写入 baseline，旧 poll 恢复后仍可能发布 W1，再把 baseline 写回 W1。

`o.mu` 保护了 map 的访问，没有保护完整的读取、决策、发布及提交过程。持久 operation 去重只能阻止同一个 watermark 重复发布，无法判定两个不同 watermark 的先后。

**第二种，本机真实提交了答复，却错误确认了另一条外部答复。**

本机提交 L 后，外部会话快速产生新回复 X。`OnDispatchFinished(..., true)` 重新读取 Provider 当前最新快照，把 X 当成本机已经提交的位置。

当 `nativeRef` 为空时，回调的匹配条件还会退化到 mission 和 slot。

`finalCommitted` 能证明本机存在一次成功终报，不能证明重新读取到的最新 watermark 属于该终报。

**最小修复**

按绑定身份串行化观察提交，或增加观察请求序号和条件提交。完成回调只确认能够与本机最终答复对应的原生 turn 或 watermark。

---

### P1-03　`Running && ReplyCompleted` 的两次事务仍暴露临时 idle

源码依据：

- `core/observer.go:156–165,297–306,370–383,458`
- `observer/observer.go:310–325`
- `core/sibling_context.go:168–195`
- `adapter/execute.go:43–69`
- `core/execution_lifecycle.go:164–173`

三处 `ActiveTurnID != ""` 检查确实能够保护事务执行当时仍被本机拥有的 turn。

但发布外部定稿的事务会先将 Session 写成 idle，再由另一次事务恢复 running。

反例：

1. 外部会话 A 仍在运行，同时已有定稿。
2. 发布定稿事务写入 idle 并提交。
3. 同工作区中的本机角色 B 发起写任务。
4. `ListRunningWorkspaceSessions` 读取临时 idle，跳过 A。
5. B 的执行准入只检查活跃写租约。
6. 观察器恢复 A 的 running。

这已经超出单纯界面闪烁的范围，可能影响工作区写冲突预检。尚未证明外部会话此时确实在写文件。

另外，若本机 turn 在一次外部观察期间完整经历开始与结束，提交时 `ActiveTurnID` 又恢复为空，旧快照仍可能被接受。

**最小修复**

把最终目标状态作为 `PublishObservedTurnReport` 的输入，在同一事务中写入消息和最终 Session 状态。增加绑定或 Session revision 的条件校验。

---

### P1-04　Stop 通知独立之后，仍然存在跨代误取消和重复 Stop

源码依据：

- `core/control.go:54–129,139–176`
- `core/hooks.go:80–88`
- `adapter/manager.go:190–197,363–372`
- `api/server.go:901–911`
- `Transport/PigeonHTTPClient.swift:360–373,491–514`

`fireStopHook()` 在释放 hook mutex 后同步调用已注册函数。当前默认回调为 `CancelAll`，没有发现默认装配下的递归 Stop 或锁重入死锁。

但它不携带被停止的 epoch。

反例一：

1. Stop 提交 epoch 变化。
2. 在调用 `fireStopHook()` 前被调度暂停。
3. 另一设备完成 Rearm，并注册新代际任务。
4. 原 Stop 恢复后执行 `CancelAll()`。
5. 新代际任务一起被取消。

反例二：

1. Stop 成功提交，回执丢失。
2. 另一设备完成 Rearm。
3. Swift 自动重试相同 `msg_id` 的 Stop。
4. API 虽然解析 `msg_id`，调用 Hub 时却没有传入。
5. 新一轮 Stop 再次生效。

**最小修复**

Stop 通知携带被失效的代际，只取消对应旧任务。设备 Stop 使用 `(deviceID, msgID)` 持久去重，重复通知与重复执行控制状态变更分开处理。

---

### P1-05　终报和提案缺少与启动阶段对称的授权校验

源码依据：

- `adapter/codex.go:224–253`
- `adapter/run_sink.go:197–266,293–301`
- `core/execution_lifecycle.go:45–72,288–295,402–408,427–444`
- `core/elevated_retry.go:138–182,268–286`
- `core/handoff_proposal.go:380–413`

反例：

1. Runner 已完成，最后一次检查 context 时尚未被取消。
2. Stop、Rearm 在 `OnDone` 调用前完成。
3. `OnDone` 使用独立的 Background context 提交终报。
4. `validateExecutionScope` 检查当前 Hub 已恢复、议题有效、Run 存在。
5. 旧 operation 的 epoch 并未在此重新验证。
6. 旧终报仍可能写成 completed，并触发后续提案。

`FinishExecution` 也只传递 SessionID，缺少 expected turn。

对于 `BeginExecution`，当前还只验证 operation 存在且 epoch 一致，未完整核对 operation kind、RunID、状态、授权参数以及 Gate 消费身份。真实生产派发来源是可信内部调用链，我没有发现仅凭外部请求即可伪造这个内部调用的证据。

**最小修复**

将 operation、epoch、session、turn 和写租约身份贯穿成功终报路径，使用条件更新完成收尾。对已经失效的执行可以保留中断审计记录，不再生成正常成功结果或新的授权提案。

---

### P1-06　`mission_rev` 的事件投影已修复，命令回执仍能把版本写回去

源码依据：

- [State/PigeonReducer.swift:187–249](apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift#L187)
- `State/PigeonReducer.swift:302–342,366–371,388–396,431–479`
- `State/PigeonStore.swift:1313–1324`

反例：

1. A 发帖成功，服务端产生 rev 11，但 HTTP 回执延迟。
2. B 再操作，产生 rev 12。
3. A 通过 WS 已经推进到 rev 12。
4. A 收到原发帖回执。
5. `apply(postResult:)` 无条件写入 `result.rev`，状态退回 11。
6. A 下一条命令再次遭遇 `STALE_REV`。

同类问题还包括：

- `apply(createdMission:)` 对已有议题进行无条件替换。
- `apply(detachedSession:)` 在判断 revision 之前已删除同 slot 的活动 Session，旧解绑回执可能移除更新的绑定。
- `apply(control:)` 和 `apply(stop:)` 对控制状态采取无条件覆盖。

用户特别指出的 `mission.updated`、正常 `mission.archived`、`session.detached` 三个事件分支，我没有发现它们会直接把已经推进的 mission rev 降低。

但异常 archive 投影的 `current.rev + 1` 还可能人为制造不存在的更高版本。

**最小修复**

事件、命令回执、快照共用同一套实体版本合并规则。旧回执仍可补齐缺失消息，但不能回退实体版本，也不能在版本判断之前执行删除副作用。

---

### P1-07　`0a53d7c` 修复了跨 generation 抢占，同代旧快照仍可覆盖 WS 新状态

源码依据：

- [State/MissionRefreshCoordinator.swift:102–236](apple/Packages/PigeonKit/Sources/PigeonKit/State/MissionRefreshCoordinator.swift#L102)
- `State/PigeonStore.swift:988–1028,2237–2240,2281–2301`
- `State/PigeonReducer.swift:52–75,187–198`

当前仲裁识别 request identity、generation、streamID 和请求 sequence。这对重连后的旧请求非常有效。

问题在于，同一个 generation 内，WS 事件与 HTTP snapshot 没有共同的提交顺序。

反例：

1. `STALE_REV` 触发权威快照请求 S，服务端快照 highWater 为 100。
2. S 的网络返回延迟。
3. 当前 WS 收到 seq 101 的完整消息投影，推进 cursor 和 mission rev。
4. 该投影已有完整消息，不要求再次刷新快照。
5. S 返回，generation 和 streamID 仍匹配。
6. Coordinator 判定 `.apply`。
7. Reducer 将 missions、sessions、control、roles 等整体替换为 seq 100 的内容。
8. cursor 仍然保持 101。

此时客户端可能已经丢掉 seq 101 对实体状态的影响，常规事件补拉也不会再次得到它。

另一个窗口是较新的 refresh demand 已到达，旧响应仍允许 `.apply(clearPending: false)`，之后才执行下一次获取。若下一次获取失败，旧状态会停留更久。

**最小修复**

快照提交同时比较服务端 highWater、当前已应用 cursor 和已接受的实体版本。过旧响应保留刷新需求并重新获取，不能整体覆盖。

---

### P1-08　`pendingRefresh` 记录正确，但负责执行它的任务仍可能退出

源码依据：

- `State/PigeonStore.swift:183–184,789–831,1044–1065,1075–1105,1181–1219`
- `State/MissionRefreshCoordinator.swift:154–167,225–236`
- `Transport/PigeonHTTPClient.swift:497–500`

两个反例。

**首次历史加载被旧 generation 阻塞。**

G1 加载议题历史，`messageLoadCounts[M] = 1`。G2 开始重连时，`loadMissingMissionMessages` 依据未分代的计数跳过 M，因而没有机会进入 Coordinator 的 generation 抢占逻辑。

G1 之后取消，普通 `.load` 又未必具有 pending demand。若没有其他触发，M 可能一直缺历史。

**同步循环误退出。**

WS 补充读取过程中，HTTP Session 被其他请求重置。`URLError.cancelled` 转成 `CancellationError`，`runSyncLoop` 在第 817 行直接 return。

此时外层 Task 未必真正被取消，generation 也可能没有变。pending 虽然保留下来，却可能没有活跃循环继续消费。

**最小修复**

在途计数按 generation 和 request identity 管理。区分调用任务取消和传输层取消，后者应进入恢复路径。让真实在途状态与 Coordinator 共用一个来源。

---

### P1-09　`ComposerRevisionState` 覆盖了值变化，仍漏掉相同内容的新意图

源码依据：

- `UI/MissionComposerView.swift:129–147,745–798,802–874,1298–1319`
- `UI/MissionChatView.swift:625–630,684–692`
- `UI/MessageRowView.swift:452–476`
- `State/ComposerIntent.swift:198–214`

我逐项检查了草稿输入、粘贴图片、删除图片、清空图片、议题切换、快捷转发和上传失败。

普通图片替换通过删除与新增完成，未发现独立绕过 revision 的替图赋值入口。

剩余两个窗口：

**同文本快捷转发。**

角色 A 正在发送内容 X，用户通过某条消息把相同的 X 转发填入角色 B。`setDraft` 因 `newValue == draft` 直接返回，没有递增版本。A 的成功回执会把用户为 B 准备的草稿清空。

**异步导入发生 A → B → A。**

iOS PhotoPicker 和 macOS Drop 在回调时只比较原议题 ID。期间切换议题再返回 A，迟到结果仍可能进入已经重置的 Composer。macOS 文件导入回调缺少同等来源校验。

**最小修复**

显式转发、重新填入草稿等用户意图操作，即使文本相同也更新对应版本。为图片选取批次记录 Composer 生命周期代际和配对身份。

未发现普通发送完成路径中 `submissionID` 被另一次普通提交直接复用的问题。

---

### P1-10　非 UUID 自定义会话 ref 仍能串会话

**性质：原遥测身份问题残留。**

源码依据：

- [telemetry/provider.go:54–79,134–206](internal/telemetry/provider.go#L54)
- `telemetry/provider.go:582–600`
- `telemetry/mcode.go:78–90`
- `telemetry/codex.go:66–75`
- `core/commands.go:223–225`
- `api/server.go:538–546`

完整 UUID 的匹配行为已经显著改善。但当前非 UUID 查询仍然允许：

```go
strings.Contains(candidate, query.raw)
```

最简单的反例：

| 输入 | 值 |
|---|---|
| 请求会话 | `session-custom-1` |
| 真实目标文件 | 不存在 |
| 唯一候选目录 | `session-custom-10/messages.jsonl` |
| 当前匹配结果 | 唯一 loose match，可能被接受 |
| 正确结果 | unavailable |

API 返回时又将查询目标的 SessionID 和 NativeRef 写回快照，使错误来源更难被界面识别。

另外：

- 完整 UUID 仅按可提取出来的最后一个 UUID 比较。
- 同会话的多个文件按候选排序保留，这一设计合理。
- 短前缀同时命中多个不同身份时会拒绝。
- 非 UUID 查询还可能通过最后十二字符的后缀匹配。
- Codex 目前主要相信文件名身份，文件内部身份一致性没有形成统一确认。

**最小修复**

完整 UUID 精确匹配；合法 UUID 短前缀仅允许身份前缀匹配并要求唯一；其他自定义 ref 默认要求规范化后的完整身份相等。

无法证明身份时返回 unavailable。

---

### P1-11　引擎能力表已经集中声明，但实际装配仍未完全服从能力表

源码依据：

- `engine/engine.go:37–152`
- `State/EngineRegistry.swift:39–110,124–180`
- [cmd/pigeond/roles_wiring.go:69–90,118–140](cmd/pigeond/roles_wiring.go#L69)
- `adapter/manager.go:161–184`
- `adapter/catalog.go:193–216,390–395,442–492`
- `adapter/agy.go:130–142`
- `Models/PigeonModels.swift:267–272,447–461`

四家引擎当前的主要声明，包括 ID、别名和能力布尔值，两端一致。

实际存在四处不同性质的问题。

**① `CanQuota` 和 `CanTelemetry` 尚未成为装配条件。**

未来给引擎增加 `CanQuota=false`，现有 switch 仍可能创建对应 Provider。若新增第五家已知引擎但忘记增加 switch 分支，则可能向聚合器传入 nil Provider，刷新 goroutine 随后调用它。

当前四家都具备对应分支，所以这是明确的扩展风险。

**② `agy` 的省略 efforts 推断目前正确，但执行默认值仍可能漂移。**

Go 用空 slice 表示独立模型没有 effort，`omitempty` 将其省略。Swift 在 `model.defaultEffort == nil` 时返回空选项，能够识别这个约定。

但用户切换到不支持 effort 的模型后，清除议题覆盖值，角色级默认 effort 仍可能重新参与解析，随后被 `ComposerIntent` 冻结。Go 有模型缓存时会抑制它，缓存缺失时 fallback 可能保留它。

**③ 别名与 hint key 的语义尚未完全一致。**

Swift 把 `hintKeys` 纳入引擎身份 lookup，Go Normalize 只处理 ID 和 Alias。当前集合相同，未来单独增加 hint key 时会分歧。

`agy` Runner 实际只读取 `ProviderHints["agy"]`，登记的 `antigravity` hint 仍可能无效。

**④ 本次实际扩大了可执行别名集合。**

`f088edd:adapter/manager.go:208–217` 原来主要处理 `dsf`、`m4`。新版本除了修复 `antigravity`，还让 `deepseek`、`deepseek-flash`、`minimax`、`minimax-code` 等别名进入实际 Runner 查找。

它们属于已注册引擎别名，未发现任意未知引擎自动获得执行权。但这一兼容行为值得明确记录。

**最小修复**

在装配函数实际消费能力标记，对已知但未装配的能力明确降级或启动时报配置错误。将 effort 支持判断用于最终有效执行参数，统一 hint key 解析。

---

### P1-12　`pollcache` 防住了旧配置，防不住同配置中的迟到结果

源码依据：

- [pollcache/pollcache.go:184–213](internal/pollcache/pollcache.go#L184)
- `pollcache/pollcache.go:219–259,270–324,328–343`
- `telemetry/provider.go:239–248`

配置 generation 的实现是有效的。旧配置的刷新结果不能直接覆盖新配置。

但 Reconfigure 启动的后台刷新、定时刷新和显式 Refresh 可以属于同一 generation。

反例：

1. 配置 G 下的刷新 A 开始。
2. 同配置刷新 B 开始。
3. B 返回较新的真实数据并写入缓存。
4. A 迟到，返回旧数据或超时。
5. A 仍然通过 generation 校验。
6. 新缓存被覆盖，或被错误标记 stale。

另有三个边界：

- 父 context 主动取消与 Provider 超时共用处理路径，取消期间仍可能向缓存写入 timeout 状态。
- 缓冲为 1 的 result channel 避免迟到发送阻塞，但不能终止不理会 context 的 Provider。
- `provider.Snapshot` 所在的独立 goroutine 没有 panic 恢复，外层 role refresh 的 recover 无法捕获它。

`Reconfigure` 持锁调用 `initialCacheEntry`。当前未配置 Provider 按约定立即返回，未发现当前实现必然死锁；但未来该调用一旦阻塞或 panic，锁的释放也有风险。

**最小修复**

增加每 slot 的刷新序号，或合并同 slot 在途刷新。父 context 取消时丢弃结果；限制不合作 Provider 的并发数量；在真正执行 Provider 的 goroutine 内隔离 panic。

---

### P1-13　角色刷新能够合并请求，但最后一次失败可能永久留下旧配置

源码依据：

- [cmd/pigeond/role_refresh.go:44–101](cmd/pigeond/role_refresh.go#L44)
- `cmd/pigeond/serve.go:243–256,341–346`

`Trigger` 和 `Close` 的互斥关系正确，重建过程在锁外运行，已接受的 pending 执行能够排空。

反例：

1. 唯一一次角色变更触发 rebuild。
2. quota 重配置成功。
3. telemetry 重配置 panic，或者 `ListRoles` 返回错误。
4. recover 吞掉 panic，pending 已被清空。
5. 之后没有新角色变更触发下一轮。

结果是额度和遥测可能长期采用不同版本的角色集合。

另一个风险是 `ListRoles(context.Background())` 或重建调用持续阻塞，`Close()` 使用无期限 `wg.Wait()`，关停流程也会停在那里。

**最小修复**

给重建设置有界 context，记录失败并保留一次可合并的重试需求。先构造双方配置，再进行更新。不要引入独立任务调度框架。

---

### P1-14　shutdownCoordinator 只有 transport timeout，没有 drain timeout

源码依据：

- `cmd/pigeond/shutdown.go:60–92`
- `cmd/pigeond/serve.go:189,202,317–347`
- `adapter/manager.go:226–245,337–359`

并发 `admin reload` 和 `SIGINT/SIGTERM` 的主要仲裁正确：

- 先获得 `RequestDrain` 的调用决定最终回调。
- reload 先到则保留 400ms grace。
- signal 先到则后来的 reload 不再追加 grace。
- `sync.Once` 避免重复关闭 channel。

问题是 25 秒 `shutdownTimeout` 在 drain 完成之后才开始计时。

若 Runner、Provider 快照或完成 hook 挂住，`awaitShutdownDrain` 可以无限等待。`defer runnerManager.CancelAll()` 也只有等 serve 返回才有机会运行。

**最小修复**

明确两阶段截止时间。允许正常排空，到期后主动取消，最后有界等待资源释放并留下中断记录。

不要让 transport 的超时数字被误解为整个进程的最大退出时间。

---

### P1-15　已提交派发与 Manager 占位之间仍存在关停丢单窗口

源码依据：

- `core/dispatch_cmd.go:443–465,552–595`
- `core/hooks.go:64–77`
- `adapter/manager.go:299–335`
- `adapter/lease_renew.go:46–53`
- `core/recover.go:98–111`

反例：

1. Hub 已提交派发，或者 Gate 已经一次性 consumed。
2. `fireDispatch` 创建 goroutine，但该 goroutine 尚未执行。
3. reload 进入 drain，Manager 当前 `runs` 为空。
4. 关停回调立即完成。
5. 迟到的 dispatch 进入 `HandleDispatch`，被 draining 拒绝。
6. `reportFailure` 与数据库关闭竞争，失败结果被忽略。
7. Recovery 主要依据 `report.progress` 找未完成执行。这个任务可能一直没有进度消息。

最终可能留下已接受或已消费、却没有执行终态的记录。

对用户特别询问的 `reportFailure + fireDispatchFinished(..., false)`，我核实了拒绝任务没有占位，回调也不会直接推进观察水位。主要风险来自拒绝结果的持久化和关停计数。

另外，draining 检查先于 operation 去重。若相同 operation 在活动期间被再次送达，可能被写入 RELOADING 失败。正常审批消费回放的路径已经避免重复派发，因此这属于需要防御的内部重复投递情形。

**最小修复**

让已经接受、尚未进入 Manager 的派发也参与 drain 计数。关停期间在持久消费审批之前完成准入仲裁。Recovery 应能识别缺少首次进度的未完成 operation，记录中断，避免自动重放执行。

---

### P1-16　UDS 提前释放实例锁，可能破坏下一次异常退出检测

源码依据：

- `cmd/pigeond/serve.go:109–164,333–355`
- [uds/server.go:135–165](internal/uds/server.go#L135)
- `uds/marker.go:34–46,64–72`

`Serve()` 返回时会立即关闭 UDS Server 并释放实例锁。上层随后才等待 drain、停止 observer、关闭数据库及删除运行标记。

反例：

1. 进程 A 的 UDS Serve 提前返回，实例锁释放。
2. A 仍在执行排空或资源清理。
3. B 获得锁，启动恢复，替换 running marker。
4. A 继续执行旧的 `removeMarker()`。
5. 清理函数仅根据路径删除，可能删除 B 的 marker。
6. B 随后异常退出，下一次启动可能无法可靠识别该异常。

此外，`Serve()` 中直接调用 `Close()` 也可能与正在执行的优雅 `Shutdown()` 竞争，使活跃连接提前关闭。

`serve.go:268–308` 还允许 HTTP 已开始运行后因 APNs 配置失败走提前清理支路，未完整经过统一排空。

**最小修复**

实例锁由 daemon 生命周期持有，完成数据库、运行标记及执行器清理后最后释放。marker 删除核对实例身份。所有已开放服务入口的启动失败统一经过有界关闭流程。

---

### P1-17　`cmdMu` 保留了，但审批、撤销和实际派发仍有事务间隙

源码依据：

- `core/commands.go:92–139`
- `core/devices.go:232–261`
- `core/gate.go:64–71,118–142,185–243`
- `core/dispatch_cmd.go:552–604`
- `uds/server.go:299–310`
- `store/store.go:76–86,307–324`

Core 拆分后设备命令仍统一经过 `cmdMu`，主要写事务也没有因为拆文件而消失。

不过现有边界存在两类缺口。

**撤销竞态。** `DeviceActive` 在取得 `cmdMu` 之前执行。请求通过活跃检查后暂停，管理员可以先取得锁并完成撤销，旧请求随后取得锁继续提交派发。相关写事务未重新核对设备状态。

**审批分阶段提交。** `decideAs` 提交 approved，随后重新读 Gate，再调用 `ConsumeGate` 或 `consumeHandoffDispatch`。中间发生请求取消或读取错误时，可能停留在 approved。第 558 行的读取错误还被忽略。

UDS 的 `AdminDecide` 直接调用 `Hub.Decide`，没有进入设备命令的后续消费和派发逻辑。若该入口允许审批执行型提案，需要明确其语义。

**最小修复**

在取得命令锁之后复核设备有效性。将执行型 Gate 的决定与消费尽量纳入同一短事务，明确区分普通 Gate 与执行型 Gate 的管理入口行为。保留事务提交后的实际外部执行。

---

## P2 — 建议随业务修改逐步治理

### P2-01　`report.done` 新格式主路径正确，历史兼容和冲突字段仍不完全一致

源码依据：

- [core/hub.go:369–400](internal/core/hub.go#L369)
- [Models/MessageSemantics.swift:230–269](apple/Packages/PigeonKit/Sources/PigeonKit/Models/MessageSemantics.swift#L230)
- `Models/MessageSemantics.swift:395–399,500–510`
- `core/execution_lifecycle.go:419–444,469–487`
- `core/report.go:125–131`
- `testdata/contracts/report_done_fixtures.json:9–146`

我直接按双方判断顺序构造了以下反例。

| 输入 | Go 推送分类 | Swift 展示 | 裁决 |
|---|---|---|---|
| `local_dispatch + done`，正文以「执行失败」开头 | done | 完成 | 一致 |
| `mcp_report + done`，正文以「【外部会话同步】」开头 | done | 完成，保留原前缀 | 一致 |
| `local_dispatch + failed`，正文包含外部同步标记 | failed | 失败，非外部 | 一致 |
| 无结构化 origin，正文中间出现外部同步标记 | external_sync | 非外部 | **分歧** |
| 旧行只有 `external_sync=true` | external_sync | 非外部 | **分歧** |
| 旧行正文以空格再接「执行失败」 | failed | 完成 | **分歧** |
| `external_sync + failed` | external_sync | 外部同步且失败 | 表达优先级不同 |
| `truncated=true` | 不参与分类 | 可解码为 true | 未完整贯穿展示 |

因此，用户特别提出的「本机或 MCP 正文碰巧出现标记」在完整的新结构化字段下，主要分类路径已经闭环。

但 APNs 的 summary 模式还会在 `apns/client.go:242–252,295–305` 无条件剥离外部同步前缀。这意味着 Swift 保留的本机原文，在锁屏摘要中可能被删除一段。

另外，失败终报在 `execution_lifecycle.go:473,487` 经过长度裁剪，仍然固定写入 `Truncated=false`。上游 `run_sink.go:295–299` 还可能更早截断失败详情。

`core/sync.go:275–285` 修复了 `artifact_ids:null`，但完全缺少该字段的历史数据仍无法直接满足 Swift 的必需数组解码。

**最小修复**

继续保留共享 JSON fixture，增加冲突字段、旧布尔标记、正文中间标记、前导空白、缺失字段、真正截断的失败消息等契约样本。统一定义结构化状态、来源、摘要清理三个独立维度的规则。

目前六条新格式和三条历史格式样本不足以证明完整兼容。

---

### P2-02　APNs 默认零正文边界保留，主动摘要仍有脱敏覆盖缺口

源码依据：

- `cmd/pigeond/apns_preview.go:34–55,64–81`
- `core/hub.go:246–255,338–341`
- `apns/client.go:110–126,170–184,220–252,295–337`

核实默认 `none` 模式不会把消息正文放进 `Preview`，只有 `summary` 会读取候选文本。候选限制为 512 rune，最终摘要限制为 80 rune，并经过最终正则脱敏。

残余风险：

- `/opt/project/private.txt` 一类不在当前路径匹配集合中的绝对路径可能保留。
- 短密码、短内部标识和没有已知前缀的敏感内容可能保留。
- Mission 标题、工作区名称等元数据主要执行空白清理和限长，没有经过同等级的敏感文本过滤。
- `PigeonStore.swift:494–499,657–684` 中解绑时的 Token 清除属于 best effort，与迟到注册请求存在顺序竞争。旧设备服务端记录仍可能为 Active。

未发现 Wave 7 让原始正文直接绕过 `alertBody` 最终脱敏的路径。实际锁屏内容是否泄露需要结合具体数据和 APNs 配置判断。

**最小修复**

保留默认 none。扩大摘要和元数据敏感字段覆盖范围，APNs 注册与清理增加配对代际及请求顺序约束。

---

### P2-03　archguard 仍存在形式满足、行为失守的可能

源码依据均位于 [internal/archguard/archguard_test.go](internal/archguard/archguard_test.go)。

| 守卫 | 行号 | 反例与不足 |
|---|---|---|
| `isStdlib` | 95–103 | 已修正 `pigeon/...`。其他不含点号的本地模块路径仍可能被当成标准库 |
| Protocol 纯净性 | 215–231,1213–1252 | 在其他文件引入文件写入等副作用，避开当前指定 import 禁止集合；同时 `sync.go` 仍被强制绑定具体文件名和 import |
| Observer 只读 | 239–271,1260–1271 | 允许 `store`、`os/exec` 和其他标准库。边界测试无法单凭 import 判断是否发生写操作 |
| SQLite 委托 | 551–578 | 主要识别直接 Selector 调用，函数值间接调用会降低检测能力 |
| SQLite DSN | 429–459,916 | 表达式分析会因调用参数中存在 immutable 字面量而接受表达式，即便实际返回值没有使用该参数 |
| pollcache | 998–1030,2892–2929 | 直接依赖控制较强，反向依赖检查只覆盖指定目录。强制恰好使用三个包也会限制合理实现调整 |
| 议题遥测维度 | 1649–1707,2385–2456 | 文件族与声明聚合优于固定单文件，但注释、无效代码仍能满足 Contains；合法文案修改也可能误报 |

当前生产源码中，我全仓检索了 SQLite 打开入口。实际外部数据库路径仍通过：

- `discovery/sqlite_helpers.go:21`
- `observer/providers.go:321`
- `rosqlite/rosqlite.go:17–31`

未发现生产代码绕过统一只读入口。这里需要区分实际实现成立与守卫能否证明未来始终成立。

**最小修复**

优先加强涉及写权限、外部命令、数据库打开和授权依赖的行为检查。标准库识别使用 Go 包元数据，减少对函数名、文件名、注释和中文文案的依赖。

不要继续扩大字符串禁止列表。

---

### P2-04　SwiftUI 重绘隔离取得进展，主要计算热点仍在父级

源码依据：

- `State/PigeonStore.swift:44–98,1189–1218`
- `State/ConnectionCoordinator.swift:66–79`
- `UI/MissionChatView.swift:27,80–109,162–171`
- `UI/MissionTimelineView.swift:111–150,244–266`
- `UI/MessageRowView.swift:57–75`
- `State/HumanPresentation.swift:146–147`

我重新统计了 `@Published` 声明，确认由 **44 降至 37**。

无状态推进的在线 heartbeat 已经能够避免写入整个 `state`，也不再无条件刷新同步时间。这是有实际价值的热路径优化。

剩余最高收益的两个热点如下。

**热点一：聊天父级仍然观察完整 Store。**

与当前议题无关的 quota、telemetry、其他议题事件等 Published 变更，仍有可能触发 `MissionChatView.body` 重新求值。其间重新执行全量消息筛选和 Session 索引构造。

**热点二：窗口内每行仍有重复的 Session 扫描。**

这里需要纠正一个可能的误读。当前父级没有先构造完整历史的 `MessageRowDisplayModel` 数组，实际是在窗口 `ForEach(slice.displayed)` 内创建模型。

但 `MessageRowDisplayModel.make` 又执行：

```swift
sessions: Array(sessionsByID.values)
```

随后作者解析继续线性查找。消息过滤阶段同样存在按消息扫描 Session 的操作。

因此仍有近似 `O(M × S + W × S)` 的重复工作，其中 M 为历史消息数，S 为议题会话数，W 为展示窗口大小。

**最小修复**

为当前议题生成具有稳定相等判断的页面输入，作者解析直接使用 Session 字典。先解决这两个热点，再决定是否有必要引入更大规模的状态框架迁移。

另一个值得顺手修正的问题是 `MissionTimelineView.swift:39–40,316–335`。纯滚动计划返回 `calibratesBottom=false` 时，实际执行器仍无条件执行延迟二次滚动。状态机测试目前不能完全代表真实 UI 的滚动行为。

---

### P2-05　Markdown 引用深度已受控，列表与表格的资源放大仍然存在

源码依据：

- `State/MarkdownDocument.swift:146,228–262,279–358`
- `State/MarkdownDocument.swift:498–504,651–660,729,797–820,828–862`
- `UI/MarkdownMessageView.swift:244–252,325–343`

两个 `NSCache` 使用不可变缓存对象。当前没有发现明显的共享可变对象竞争。

并发 cache miss 仍可能重复解析同一内容，但这是额外计算开销。引用递归深度限制为 2，围栏代码和深层引用也有相应降级路径。

尚有两个不同的资源上界问题。

1. 列表构建虽然使用 stack，最终 `snapshot()` 仍递归展开，没有显式列表深度上限。
2. 表格按 header 的列数补齐每一行。一个宽表头配大量极短的行，可以用较小的原文构造大量空字符串和 Grid 单元格。

例如，约 1,000 列的表头和 10,000 行仅有两列的文本，可能扩展到约千万个单元格。实际触顶程度受输入限制和设备内存影响。

缓存成本又是按原始 UTF-8 字节计算，无法反映解析后结构的真实体积。

**最小修复**

增加列表深度、总节点数、表格列数和总单元格预算。超出预算时降级为普通文本。保留现有 NSCache 和引用深度限制。

---

# 三、确认已经真正闭环的 Wave 7 成果

以下只列本次直接核对源码后能够确认的性质。

## 3.1 执行生命周期

### 四类派发来源均经过 operation epoch 校验

| 来源 | operation 生成或消费位置 | 审计结果 |
|---|---|---|
| 普通 dispatch | `core/dispatch_cmd.go:309–375,459–465` | 使用持久 operation |
| `elevated_once` | `core/dispatch_cmd.go:318–375,552–579` | 审批后使用原 operation |
| 交接提案 | `core/handoff_proposal.go:474–508,563–590` | 消费时生成当前 epoch 的 operation |
| 提权重试 | `core/elevated_retry.go:182,213–229,268–286` | 生成新的当前 epoch operation，仍需人工批准 |

这些实际进入 Manager 的派发最终经过 `adapter/execute.go:92` 和 `core/execution_lifecycle.go:121–152`。

缺失 operation、空 operation、旧 epoch 都有明确拒绝路径。

允许旧 Run 上创建新的已授权 operation 是有意保留的设计，`core/lease_control_test.go:691–754` 的源码也明确表达了这一意图。直接要求 `run.Epoch == ctrl.Epoch` 会误伤合法的新授权。

### 并发写任务同时互斥失败的原始竞态已修复

`adapter/manager.go:299–335` 将 draining、去重、权限判断、冲突判断和占位统一放在 `m.mu` 内。

原先两个 writer 分别完成占位、随后都观察到对方并互相拒绝的交错已经消失。

正常拒绝路径在解锁后报告失败，未触发本机最终回复确认。没有发现 Manager 锁与 Hub 回调之间的必然死锁。

### 过期租约重新授予 fence 的原始漏洞已修复

`core/lease.go:161–171` 明确拒绝过期、失效、owner 不符、turn 不符、fence 不符或 epoch 不符的续订。

`adapter/execute.go:124–145` 的收尾顺序正确：

```go
renewCancel()
<-renewDone
ReleaseWorkspaceLease(..., lease.Fence)
```

对用户提出的三个交错，我的静态判断如下。

| 交错 | 结论 |
|---|---|
| 系统休眠超过 TTL | 不会通过 Renew 获得新 fence，但恢复后进程可能早于续租检查继续运行 |
| 续租在取消前刚好返回错误 | 会记录失败并执行取消，未发现双重释放；已提交成功终报无法自动撤销 |
| Hub 急停 | 租约先失效，后续 Release 遇到 stale 不会释放新 owner 的租约 |

没有发现内生的双释放或循环等待。若底层续租调用拒绝响应 context，等待 `renewDone` 仍然可能无界阻塞。Release 返回错误被忽略时，也可能留下直到 TTL 才消失的租约。

## 3.2 观察器和最终答复提交

`core/observer.go:156–165,297–306,458` 的三处检查确实保护了仍在活跃的本机 turn。

`adapter/manager.go:114–123`、`adapter/execute.go:111`、`adapter/run_sink.go:244–255,295–301` 已正确区分：

- 已产生终态。
- 终态已提交。
- 最终答复已提交。

Runner 在提交答复之前 panic，普通取消进入失败终态，或 `ReportExecutionDone` 返回错误，都不会单纯因为执行结束就得到 `finalCommitted=true`。

成功提交后的 panic 保留已提交事实也合理。

剩余的问题集中于确认了哪一条原生回复，以及没有提交后首次 poll 如何处理基线，见 P1-01、P1-02。

## 3.3 Swift 普通发送意图冻结

`State/ComposerIntent.swift:117–142,176–214` 与 `UI/MissionComposerView.swift:1245–1306` 直接证明以下参数在首次 await 前完成冻结：

- 目标议题和角色。
- provider、权限、模型、推理等级。
- native session。
- 提示词和图片内容。
- 草稿及图片版本。
- submissionID。

上传中切换角色、权限、模型或常规编辑草稿，不再直接改变本次发送的这些参数。

草稿和图片独立清理，失败保留输入，纯笔记发送不会清除图片。

## 3.4 服务端议题版本传播

我全仓核对了八处 Mission revision 增量及其对应的 `SaveMission`。

| 增量入口 | 位置 | 版本传播方式 |
|---|---|---|
| 人类消息 | `core/sync.go:538–551` | `mission_rev` |
| 绑定会话 | `core/commands.go:301–315` | `mission_rev` |
| 解绑会话 | `core/commands.go:382–399` | `mission_rev` |
| 更新 Ledger | `core/ledger.go:121–133` | `mission_rev` |
| 普通 / 提权派发 | `core/dispatch_cmd.go:402–435` | `mission_rev` |
| 消费交接提案 | `core/handoff_proposal.go:608–620` | `mission_rev` |
| 修改标题 | `core/missions.go:66–75` | 完整 Mission 的 `rev` 和 `entity_rev` |
| 归档 | `core/missions.go:162–187` | 完整 Mission 的 `rev` 和 `entity_rev` |

**未发现第九处遗漏版本传播的 Mission 增量路径。**

最后两项没有字面上的 `mission_rev` 字段，但完整实体版本已经足够，Swift 对应分支也有版本保护。

## 3.5 Wave 7c、7d、7e 的其他有效成果

- `rosqlite.OpenImmutable` 统一使用 URI 构造、`mode=ro&immutable=1` 和单连接限制。
- `pollcache` 能拒绝旧配置 generation 的迟到结果。
- `roleRefreshCoalescer` 能串行重建并合并突发 Trigger，Close 后拒绝新任务。
- `shutdownCoordinator` 保证只安装一次排空回调。
- `MissionRefreshCoordinator` 的新 generation 能覆盖旧在途请求，旧请求失败和完成不会误清已被替换的新请求槽位。
- 无状态变化的在线 heartbeat 避免了原有的重复 Published 写入。
- `report.done` 新格式的本机、MCP、外部同步、失败和中断生产路径拥有明确的结构化语义。
- 外部 SQLite 的实际只读打开方式得到保留。
- `core/artifact.go:82–86,128–196` 的逐级 `O_NOFOLLOW`、同一文件描述符复制、摘要校验、大小限制和只读对象落盘机制得到保留。
- `core/execution_lifecycle.go:526–544,601–632` 的执行产物写入仍采用摘要对象和 `0400` 权限。

### 三项安全红线裁决

| 红线 | 裁决 |
|---|---|
| 外部数据源只读隔离 | **通过本次静态复审**。未发现生产 SQLite 入口绕行 |
| 进程和产物隔离 | **部分通过**。产物保护机制保留，进程启动与取消仍有 P0 窗口，工作区授权范围也未冻结 |
| APNs 默认零正文及摘要脱敏 | **默认路径通过，摘要覆盖部分通过**。新协议没有发现直接绕过最终脱敏的路径 |

对比 `f088edd` 至本次基线，`internal/core/artifact.go`、`internal/adapter/adapter.go`、四个主要 Runner、`internal/apns/client.go`、UDS 相关文件以及 Swift HTTP client 本身均无源码差异。

因此，上述多个问题属于被这次审计暴露的遗留风险。仅凭这些文件未改变，仍然无法证明外围调用关系在 Wave 7 全程零退化。

---

# 四、反过度设计评估与后续演进建议

## 4.1 Wave 7 有没有重构过头？

**整体没有。部分抽象已经接近收益递减点。**

| 新模块 | 裁决 | 建议 |
|---|---|---|
| `internal/engine` | 值得保留 | 收紧能力声明与真实装配的一致性，停止扩展未被消费的字段 |
| `internal/rosqlite` | 非常值得 | 代码量小，安全边界明确，保持简单 |
| `internal/pollcache` | 有价值，但最接近过度抽象 | 保留共同并发机制，控制 Rules 接口复杂度，不再推广为全项目通用缓存框架 |
| `roleRefreshCoalescer` | 合理 | 保持单 worker，补失败恢复和退出边界 |
| `shutdownCoordinator` | 合理 | 补 drain 截止时间，避免继续增加关停层级 |
| `ConnectionCoordinator` | 价值中等 | 心跳行为可测，保留；不必继续拆分更细的时间戳组件 |
| `MissionRefreshCoordinator` | 很有价值 | 将请求所有权和快照提交顺序补完整，移除外围重复仲裁 |
| `ComposerIntent` | 高 ROI | 保留值对象，补配对与工作区授权身份 |
| `report_done_fixtures.json` | 非常值得 | 扩大语义反例覆盖，暂不引入协议生成框架 |

我认为目前最明显的过度设计迹象有三处。

### 第一处，能力表出现声明多于实际约束的趋势

如果修改 `CanTelemetry` 不会改变 telemetry 的装配行为，这个字段就容易制造虚假的安全感。

应优先让已有字段真正参与决策。

### 第二处，刷新状态由 Coordinator 和 Store 两边同时管理

`inFlightMessageRequests`、`messageLoadCounts`、pending demand、loaded mission IDs 同时影响能否获取消息。

P1-08 就是这种重叠职责的直接后果。

适合收敛现有状态来源，不建议再增加第三个协调器。

### 第三处，测试开始刻意冻结实现细节

典型例子是：

- 强制某个文件必须存在。
- 强制某个叶子包必须恰好使用三个标准库。
- 用大段 Swift 文本包含关系证明界面行为。
- `Models/PigeonModels.swift:447–461` 用 `__pigeon_engine_default_probe__` 这样的假值反向探测真实 effort 语义。

这里已经出现了为了保持抽象而增加跳转的情况。可以直接返回「可选、沿用默认、明确不支持」的结构化解析结果。

## 4.2 原报告 §9 的反过度设计红线

我维持原判，以下方向在现阶段仍然不值得启动：

- 微服务化或拆成多个 daemon。
- 引入 Redis、Kafka 或通用事件中间件。
- 重写 SQLite 或引入 ORM。
- 动态引擎插件系统。
- 全量替换 SwiftUI 状态框架。
- 为每一个 Hub 方法建立独立接口。
- 将全部 Hook 改造成通用事件总线。
- 全项目强制文件行数上限。
- 立即建设全套跨语言协议代码生成。

Wave 7 已经具备足够好的基本结构。现在的主要矛盾是几个关键操作缺少完整的生命周期仲裁。

## 4.3 推荐下一阶段的治理顺序

建议将下一轮限制为三个小批次。

| 批次 | 优先级 | 范围 | 最重要的验收结果 |
|---|---|---|---|
| Wave 7f-1 | P0 | Stop、启动、续租、执行终态 | 急停后的旧任务零启动，失去所有权的会话不能续租，旧终报不能跨代成功 |
| Wave 7f-2 | P0 | 工作区授权、跨配对、HTTP 控制隔离 | 改绑后旧审批失效，新配对接收旧任务图片字节数为零，额度重试不取消控制请求 |
| Wave 7f-3 | P1 | 观察水位、Swift 版本与刷新、遥测身份 | 每条定稿恰好一次，版本不回退，重连不丢刷新需求，身份不明确时返回不可用 |

以下工作可以随后按业务需求穿插：

- drain 超时和实例锁生命周期。
- Provider 故障隔离及同代刷新排序。
- `report.done` 兼容样本补全。
- Markdown 资源预算。
- 聊天页面热点优化。
- archguard 从文本约束向行为约束迁移。

其中关停、实例锁和审批消费问题，若近期准备发布自动升级、频繁热重载或无人值守执行能力，应提前处理。

**我的建议是冻结横向架构重构，完成上述针对性修复后切回业务功能迭代。**

不建议启动一个以继续拆文件、继续增加 Coordinator、继续抽象为主要目标的 Wave 8。

---

# 五、静态审校与仍需验证的边界

## 5.1 本次已经核实

- 指定基线、分支、标签和本地工作区状态。
- 两份历史报告及其归档关系。
- 四条实际派发与审批路径。
- 执行、取消、租约及终态回写调用关系。
- 八处 Mission 版本增量和对应事件投影。
- Swift 发送、图片变更、回执、快照、配对与 HTTP 重试路径。
- 新并发组件的锁、channel、generation、context 和 panic 边界。
- 当前生产 SQLite 打开入口及产物复制机制。
- Go 与 Swift 的 `report.done` 分类行为。
- 原有测试源码及架构守卫能够覆盖的范围。

## 5.2 仍需受控并发、真机或压测验证

以下是建议的验收场景，本轮没有执行。

| 验证场景 | 应观察的结果 |
|---|---|
| `BeginExecution` 成功后、spawn 前 Stop | 旧子进程启动次数为 0 |
| Stop 请求断连或持久化失败 | 本机立即停止新执行，存量任务收到取消 |
| 写任务期间解绑、重绑 | 旧 turn 不再成功续租 |
| 休眠超过 TTL 后恢复 | 旧 writer 在恢复写入前失去执行资格 |
| 审批后更换工作区 | 原审批不能作用于新目录 |
| poll 先于绑定回填 | 历史定稿仍静默补入且恰好一次 |
| W1、W2 观察逆序完成 | W1 不能覆盖 W2 |
| WS rev 12 后迟到 rev 11 回执 | 本机保持 rev 12 |
| 旧快照晚于 WS 增量 | 已应用实体不能回退 |
| 上传第一张图片期间切配对 | 新服务端收到的旧图片字节数为 0 |
| quota 重试与 Stop 并行 | Stop 请求不受影响 |
| reload、SIGTERM、阻塞 Runner 并发 | 有界退出，单实例锁与 marker 顺序正确 |
| 超宽表格、深列表、混合引用 | 解析和渲染的内存、耗时有明确上界 |
| 长消息、图片、跨议题高频 telemetry | 真机重绘次数、滚动延迟和主线程耗时可量化 |

**本轮严格只读。没有修改源码、测试、配置或文档，没有运行 Go/Swift 测试、race detector、构建、真机、压力测试或 APNs 实发，也没有创建额外审计文件。结束时 Git 工作区仍然干净。**

因此，报告中的反例代表可由现有源码推导的风险路径，不能等同于已经在真实设备上复现的故障，更不能将现有测试文件的存在视为本次测试通过。

---

# 最终裁决

**Wave 7 是一次值得肯定的架构治理，尚未完成执行安全与跨端一致性的最终验收。**

我会保留绝大多数 Wave 7 新增模块，保留单进程、SQLite、无状态 MCP、静态引擎注册和共享 PigeonKit 的总体路线。

下一阶段最重要的事情可以归纳为三个约束：

1. **每次执行都能证明自己仍然拥有当前授权。**
2. **每次异步提交都能证明自己仍然属于当前会话、配对和状态版本。**
3. **非关键功能的失败不能连带取消或终止关键控制动作。**

完成这三项之后，Pigeon 才有充分理由从目前的 **B+ / 7.8** 进入 **A− / 8.5 左右**的架构区间。

在此之前，继续扩大结构重构的收益已经明显低于修复上述具体风险。