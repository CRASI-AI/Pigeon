# Pigeon 架构全面梳理汇总与 Wave 7 演进路线图

> 口径日期：**2026-12-31** · 基线：`develop @ f088edd`（工作区干净）
> 性质：基于 `@测绘` 与 `@评审` 严格只读产出的交叉核实汇总与分阶段路线图；本文档不涉及任何生产代码修改。

## 原始工作结果报告索引

两份原始角色报告均在严格只读约束下完成，已原样归档于本目录以便长期溯源与交叉对照：

| 角色 | 归档路径 | 原始 Pigeon 消息 ID | 说明 |
| --- | --- | --- | --- |
| `@测绘` | [01-mapper-report.md](01-mapper-report.md)（`docs/wave7-architecture-review/01-mapper-report.md`） | `msg_45fe247ffaa33de69c0fa5977180c0e1` | 事实测绘：8 个 Go 巨石切片、42 项引擎触点矩阵、跨包重复机制、44 个 `@Published` 扇出与测试隔离度 |
| `@评审` | [02-reviewer-report.md](02-reviewer-report.md)（`docs/wave7-architecture-review/02-reviewer-report.md`） | `msg_cf7abe0149d82886535c2219f3ed6930` | 红队评审：健康度评分、Top 5 核心问题、并发/状态所有权推导、反过度设计红线与演进优先级 |

> 注：`01-mapper-report.md` 仅移除了同步消息头部的 `【外部会话同步】` 换行前缀，正文原样保留；`02-reviewer-report.md` 原样保留。

---

## 一、总体架构健康度与代码规模基线

**综合判断：B+（约 7.5/10）。** 早期确定的架构边界至今仍然有效，无需推翻重写，但随着业务能力叠加，复杂度已集中到包内巨石文件、异步回调时序和跨语言隐式契约中，已到达进行第一轮系统性结构治理的窗口。

### 1.1 代码规模基线（`develop @ f088edd`，合计约 83,133 行）

| 层次 | 行数 | 关键结构特征 |
| --- | ---: | --- |
| Go 生产代码 | 30,058 | 包级依赖为健康无环 DAG，`core`/`store` 保持引擎中立；包内出现多处千行级巨石文件 |
| Swift 生产代码（`PigeonKit` + `PigeonApp`） | 20,125 | 三端共享单一 `PigeonKit`，存在巨型 `ObservableObject`（44 个 `@Published`）与 2,800+ 行视图 |
| 测试代码（Go + Swift） | 32,950 | Go 280 个测试（零 `t.Parallel()` / `testing.Short()`）、Swift 194 个测试；重型集成与轻量单测混装 |

### 1.2 六条绝不能破坏的架构红线 + 三项安全边界

详见 [02-reviewer-report.md](02-reviewer-report.md) §2.2：

1. **领域内核引擎中立**：`internal/core`、`internal/store` 不理解具体模型与引擎，不保存供应商专属逻辑（`internal/archguard/archguard_test.go:103-146,1018-1030`）。
2. **最小依赖面**：Go 仅保留 4 个直接第三方依赖（`go.mod:5-10`），Swift 保持零第三方包依赖（`apple/Packages/PigeonKit/Package.swift:6-23`）。
3. **单进程装配与无状态 MCP**：维持 `serve`/`mcp`/`admin` 三入口，`cmd/pigeond/main.go:105-138` 为唯一装配点，MCP 仅通过 UDS 调用 Hub。
4. **单一网络入口**：HTTP 默认关闭，设备鉴权统一，配对完成保留唯一例外（`internal/api/server.go:323-349`）。
5. **审批、幂等与执行安全**：保持 SQLite 短事务、幂等键、乐观版本、审批 subject、一次性消费与租约 fence（`internal/core/gate.go:61-119,249-295`、`internal/store/store.go:73-88,305-335`）。
6. **三端共享核心**：保持 iOS 17 / macOS 14 基线与三端共享 `PigeonKit`，平台差异仅限导航、输入与窗口行为。

必须逐批保留的三项安全边界：
- **只读数据源隔离**：外部数据库只读 `immutable=1` 打开（`internal/discovery/discovery.go:1744-1760`、`internal/observer/providers.go:328-341`）。
- **进程及产物隔离**：进程组终止、环境隔离、安全复制、摘要与不可变对象落盘（`internal/adapter/adapter.go:257-316`）。
- **推送隐私边界**：默认无正文、主动开启摘要、限长与最终脱敏分层（`internal/core/hub.go:208-258`、`cmd/pigeond/main.go:474-536`、`internal/apns/client.go:179-181,236-343`）。

---

## 二、交叉核实确认的 Top 6 必先修风险（P0）

**原则：先止血修复具体行为与并发风险，再做纯结构拆分。** 单纯把大文件切小解决不了以下问题。

| # | 风险主题 | 核心证据（仓库相对路径 + 行号） | 问题与影响 |
| --- | --- | --- | --- |
| 1 | **执行生命周期 3 处并发漏洞** | `internal/core/gates.go:1859-1949`；`internal/adapter/manager.go:352-396,673-695,770-793` | ① 异步 dispatch hook 在 `Stop → Rearm` 后才进入 `BeginExecution` 时未校验原始 `operation.epoch`，旧任务存在重新入场窗口；② `HandleDispatch` 先占位进 `runs` 再异步查 `activeConflict`，同工作区同时抵达的两个写任务可能互相判定冲突导致双拒；③ `renewLease` 复用 `AcquireWorkspaceLease` 并丢弃返回的新 fence，休眠超时后若重获新租约，最终拿旧 fence 释放会静默失败导致租约残留。 |
| 2 | **外部观察与本机执行所有权竞态** | `internal/observer/observer.go:148-194,269-300,309-335`；`internal/core/observer.go:283-293,356-362`；`internal/adapter/manager.go:373-381,1010-1019` | ① `SyncMissionNow` 与后台 `poll` 对 `Running && ReplyCompleted` 处理分歧，手动同步可能提前推进基线导致漏发；② `HasActiveDispatch` 检查后、Hub 写事务前若切入本机新派发，旧观察可能把新执行的 `ActiveTurnID` 清成 `idle`；③ `OnDone` 写入失败后 `defer` 仍无条件触发 `dispatchFinished`，可能让观察器误消费水位。 |
| 3 | **SwiftUI 发送过程中可变 UI 状态污染** | `apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift:1970-2010` | `role`/`model`/`effort`/`images` 在异步传图前捕获，但 `permission: selectedPermission` 在传图结束后才实时读取，期间切角色会把 B 角色权限带给 A 角色；回执成功时无条件 `draft = ""` 会清掉等待期间新输入草稿。 |
| 4 | **双设备议题版本 `mission.rev` 不同步** | `internal/core/commands.go:427-444`；`apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift:182-191` | A 设备发人类备忘会递增 `mission.rev`，但广播事件 `message.appended` 投影不含 `mission_rev`（仅消息本身 `entity_rev=1`）；B 设备看到新消息后立刻发送指令会撞 `STALE_REV`。 |
| 5 | **引擎别名跨端分歧 + 遥测短前缀串会话** | `apple/Packages/PigeonKit/Sources/PigeonKit/State/ComposerRouting.swift:51-60`；`internal/adapter/manager.go:208-217`；`cmd/pigeond/main.go:589-601,630-644`；`internal/telemetry/provider.go:60-71` | `antigravity` 在 Swift 端可派发但 Go `adapter/manager.go` 不识别；`main.go` 额度分支认 `deepseek`/`minimax` 而遥测分支不认；`candidateMatchesSession` 在传入完整 UUID 时仍回退 8 位前缀子串匹配，前 8 位相同且较新的会话 B 会覆盖会话 A 的健康度。 |
| 6 | **`archguard` 缺陷与真实 Hub 零测盲区** | `internal/archguard/archguard_test.go:95-98,109,1024`；`internal/protocol/sync.go:337-401`；`internal/core/gates.go:2043,2086,2269` | ① `isStdlib` 仅检查导入路径首段是否含 `.`，会把 `pigeon/internal/...` 误判为标准库，叶包依赖白名单不严密；② 额度 HTTP 请求执行混入了共享协议包 `internal/protocol`；③ 真实 `*core.Hub` 的 `SetExecutionSessionNativeRef`、`FinishExecution`、`ReportExecutionFailed` 在全仓无直接测试调用（仅测了 fakeHub）。 |

---

## 三、结构债与耦合全景（引述测绘与评审事实）

### 3.1 Go 巨石文件内部职责切片（详见 [01-mapper-report.md](01-mapper-report.md) §1）

| 文件 | 行数 | 内部区块 | 关键耦合与拆分结论 |
| --- | ---: | ---: | --- |
| `internal/core/gates.go` | 2,438 | 11 | 正向依赖同包 12 文件 36 个符号、被 8 文件反向依赖；8 个 `*Tx` helper 须保持包内可见；**隐式依赖 `commands.go:99` 的 `h.cmdMu`**（文件内 `cmdMu` 出现 0 次）。**仅适合同包拆文件，不适合拆包**。 |
| `internal/discovery/discovery.go` | 2,193 | 9 | 无锁、无同包依赖，61 条内部引用边；SQLite helper（D7）被调用 20 处；8 个私有函数被测试直调。8 个热点中最容易拆包，首轮仍建议同包拆。 |
| `cmd/pigeond/main.go` | 1,208 | 6 | 单文件装配入口，无锁/事务；M2 `runServe`（327 行）与 M4 引擎 switch（`589-601` / `630-644`）集中装配与硬编码。 |
| `internal/adapter/manager.go` | 1,078 | 5 | `Manager.mu` 与 `runHandle.mu` 贯穿 A3/A4/A5，且 4 个引擎文件反向依赖 `runSink` 方法与 `truncateUTF8Bytes`。适合同包拆职责文件。 |
| `internal/observer/providers.go` + `history.go` | 1,042 + 798 | 6 + 6 | `history.go` 依赖 `providers.go` 的 9 个私有符号且共享 `providerResolver.mu`，实质为同一模块两半，必须同包；DSH 历史绕过 `scanHistoryLines`，`maxHistoryScanBytes` 对其不生效。 |
| `internal/api/server.go` | 964 | 8 | `ws.go` 依赖 8 个私有符号，必须同包；40 处 `writeProtocolError`、26 处 `writeJSON`。 |
| `internal/store/queries.go` | 885 | 13 | 跨区块引用仅 4 条，13 张表几乎完全正交，最容易按表拆文件；存在 `GetWorkspace`/`ListWorkspaces` 纯别名冗余。 |

### 3.2 「新增第 5 个引擎」触点矩阵与跨包重复（详见 [01-mapper-report.md](01-mapper-report.md) §2）

- **总触点 42 处**：8 类属于必须新增的引擎适配代码，约 25 处属于本不该改却被迫修改的公共编排（Go 20 处 + Swift 9 处 + 策略/契约检查）。
- **别名集合跨端/跨包不一致**：Go 5 份 + Swift 6 份别名表彼此不齐（例：`main.go` 额度认 `deepseek`/`minimax` 遥测不认；Swift `HumanPresentation` 认 `deepseek-flash`/`minimax-code` Go 不认）。
- **高价值重复实现**：
  - `quota/aggregator.go` 与 `telemetry/aggregator.go` 镜像双胞胎（9 个同名方法）；
  - 只读 SQLite `mode=ro&immutable=1` 打开 2 份同构实现；
  - zstd 寻路与解压 4 份、JSONL 正/逆向扫描 9 份、截断语义 7 种、家目录展开 5 份；
  - `NO_PROXY` 基线字面量 3 份、`walkCandidates`/`isUUID` 各 2 份、短会话引用 4 套规则。

### 3.3 Apple 端 `PigeonKit` 状态扇出与巨石视图（详见 [01-mapper-report.md](01-mapper-report.md) §3）

- **`PigeonStore.swift`（2,181 行、44 个 `@Published`）**：单一 `ObservableObject`，所有视图（含每行 `MessageRow`）均以 `@ObservedObject` 观察完整 store。每个 WS 心跳帧至少触发 3 次发布（`state`、`connectionState`、`lastSyncedAt`）；存在 **7 个 UI 侧零消费 `@Published` 属性**（`telemetry`、`telemetryError`、`workspaceTelemetryByKey`、`workspaceTelemetryError`、`artifactPreviews`、`engineCatalogError`、`isCreatingMission`）；`messageLoadCounts` 非 `@Published`，加载态不能自驱动重绘。
- **`MissionChatView.swift`（2,842 行、20 处 `#if`）**：`missionTelemetryRefreshKey` 拼接了全局 `highWater` 并挂 `.task(id:)`，其他议题事件也可能触发当前议题遥测刷新；`MessageRow` 每行观察完整 store 并线性过滤 `sessions`（最坏 `O(M×S)`）；多处纯逻辑与重复 helper 埋在 View 内。
- **`MarkdownMessageView.swift`（1,469 行）**：纯块解析器置于 `UI/` 目录；`MarkdownDocument.parse` 已有有界 `NSCache`（128 项 / 2 MiB），但行内 `MarkdownInlineFormatter.attributedString` 无缓存；引用块递归调用 `parseUncached` 不走缓存且不受嵌套深度上限约束。
- **`PigeonModels.swift`（1,813 行）**：15 处手写 `init(from:)`、41 处 `CodingKeys`；部分 DTO 降级全可选默认，与 Go 必填口径不统一。
- **3 个千行级设置页**：`PairingConnectionView.swift`（1,015）、`RoleManagementView.swift`（1,003）、`WorkspaceBindingView.swift`（992）均混杂校验、排序、解析与视图代码。

### 3.4 前后端隐式契约与测试隔离度（详见 [01-mapper-report.md](01-mapper-report.md) §4 & [02-reviewer-report.md](02-reviewer-report.md) §5, §7）

- **文案驱动语义**：`【外部会话同步】`（服务端 `Contains` vs 客户端 `hasPrefix` 不一致）、`执行失败`、`…全文见只读产物卡`、`handoff_dispatch|...` 与默认 objective 字符串仍部分依赖硬编码约定。
- **双端阈值重复**：图片数/大小、指令 32 KiB（客户端缺 UTF-8 字节预检）、产物预览 256 KiB/1 MiB、历史窗口 40/100、提案数量上限 3、推理程度 `efforts` 空数组被 `omitempty` 省略后靠客户端特判恢复。
- **测试隔离现状**：Go 侧 280 个测试**零 `t.Parallel()`、零 `testing.Short()`、零 `TestMain`、零 build tag**，大量核心逻辑依赖 `newTestEnv` 起临时 SQLite + 完整 Hub；Swift 侧 194 个测试已分层清晰（纯单测 / 内存 fake / 假 CLI / 真实网络 / 全栈 E2E），但缺少跨端共享契约夹具与受控并发交错测试。

---

## 四、Wave 7 分阶段演进路线图

严格区分**行为修复（P0）**与**纯结构拆分（P1）**，每批次独立提交、独立测试验收，绝不混改。

| 波次 | 阶段 | 目标与范围 | 关键验收抓手 |
| --- | --- | --- | --- |
| **Wave 7a-1** | P0 后端止血 | ① `Stop/Rearm` 校验原始 `operation.epoch`，Stop 取消独立于推送；② `HandleDispatch` 临界区内原子完成冲突判定与占位；③ 严格 `RenewWorkspaceLease(expectedFence)` 失败即取消并等协程退出再释放；④ 外部观察水位决策纯函数化 + 写事务内再核验 session/turn 所有权 + 完成回调区分终报提交结果；⑤ 遥测完整 UUID 精确匹配（短引用仅唯一命中才返回）；⑥ 补 `*core.Hub` 3 个零测方法。 | 受控并发/时钟屏障复现测试 + 真实 Hub 测试 + `go test -race -count=1 ./...` |
| **Wave 7a-2** | P0 双端止血 | ① `MissionChatView` 引入不可变 `ComposerIntent` + `draftRevision`，防异步传图切角色导致权限漂移与新草稿误清；② 人类备忘等变更事件投影补 `mission_rev` 并单调合并；③ 对齐 Go/Swift 执行别名（如 `antigravity`）并区分能力维度。 | Swift 状态机/上传挂起切角色单测 + 双设备 `mission.rev` 同步测试 + 引擎别名表测试 |
| **Wave 7b** | P1 守卫与引擎能力表 | ① 升级 `internal/archguard`（修 `isStdlib` 误判、将额度 HTTP 执行移出 `internal/protocol`、补 `observer` 只读守卫、把绑定文件位置的规则迁移为包/不变量守卫）；② 在装配层建立静态引擎身份与能力表，连通已有 `Runner.Capabilities()` 与 `EngineCatalog`，消灭前后端散落别名表与重复 `agy` 特判。 | 禁止依赖负例 + 能力矩阵测试（四家 + 未知引擎）；验证新接入第 5 引擎做到 `core`/`store` 零修改 |
| **Wave 7c** | P1 Go 同包拆分与收敛 | ① 同包拆分巨石：`core/gates.go`（显式保留 `cmdMu` 与 `*Tx` 契约）、`discovery/discovery.go`、`adapter/manager.go`、`cmd/pigeond/main.go`、`store/queries.go`；② 收敛高同构重复（`discovery`/`observer` 只读 SQLite 打开、`quota`/`telemetry` 共享 Aggregator、角色刷新串行合并、普通退出复用排空收尾）；③ `report.done` 增量扩展可选结构化字段（`outcome_status`/`origin`/`truncated`），新旧双格式兼容。 | 纯移动与行为增量分开提交；全量 `-race` + 跨端共用脱敏 JSON 契约夹具 |
| **Wave 7d** | P1 Apple 端解耦 | ① `MissionChatView` 拆出 `Header`/`Timeline`/`MessageRow`（传不可变展示模型，不再每行 `@ObservedObject store`）/`Composer`/`TelemetryPopover`；② `PigeonStore` 清理 7 个零消费 `@Published`，逐步拆出 `ConnectionCoordinator`/`MissionRefreshCoordinator`/`TelemetryStore`/`WorkspaceStore`/`ComposerState`（保留门面）；③ 修复心跳无变化连发、移除全局 `highWater` 触发议题遥测刷新、按代际/序号仲裁乱序快照与 pending 标记；④ 将 `MarkdownDocument` 移出 `UI/`。 | `swift test` + macOS/iOS 构建 + 关键交互（滚动、发图切角色、断网重连）实测 |
| **P2（按需触发）** | 证据驱动演进 | ① 公共受限 JSONL/zstd 工具（多模块重复修同一解析问题时提取）；② 局部试用 `@Observable`（实测主线程耗时/重绘频率确有收益时）；③ 聊天历史向前分页（需追溯超 100 条断线窗口时）；④ 会话绑定持久化引擎家族（确有跨引擎换角需求时）；⑤ 可见消息投影与会话索引缓存（长聊天实测 bottlenecks 后）。 | 需先具备对应测量数据或产品需求再立项 |

---

## 五、反过度设计红线与三问验收标准

### 5.1 明确不折腾的方向（详见 [02-reviewer-report.md](02-reviewer-report.md) §9）

- 不拆微服务 / 多常驻进程；不引入 Redis、Kafka 或通用消息中间件。
- 不重写 SQLite 存储层，不引入 ORM。
- 不把所有服务抽象成接口，不造拥有十几个方法的万能 `Provider` 接口。
- 不搞动态插件系统（编译期静态注册足够）。
- 不强行统一各引擎差异巨大的原生会话解析逻辑。
- 不全量迁移 `@Observable`、不立即引入全套协议代码生成、不以强制行数上限做机械拆分、不用通用事件总线替换 Hooks。

### 5.2 后续每次架构调整的三问验收标准

1. **扩展性**：新接入第 5 家引擎，能否保持 `internal/core` 和 `internal/store` 零修改？
2. **可修性**：修复一个消息发送、并发或滚动 Bug，能否通过一个小范围纯函数/状态机测试精准复现？
3. **隔离性**：修改推送、额度或遥测，能否机械证明不会影响审批、急停和执行授权？

---

## 六、事实核验与待验证边界

- **已直接核实（事实）**：两份原始报告内容与基线 `develop @ f088edd` 一致；Top 6 中的关键源码依据（`internal/archguard/archguard_test.go:95-98`、`internal/adapter/manager.go:352-396,770-793`、`internal/telemetry/provider.go:60-71`、`apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift:1970-2010` 等）已由 `@大脑` 复核确认；代码行数、包依赖无环与测试计数已实查。
- **静态推导 / 尚未运行复现（待验证）**：
  1. 并发交错窗口（`Stop/Rearm` 延迟派发、双写任务双拒、休眠超 TTL 续租残留、手动同步与运行中定稿竞争、观察写回覆盖新 turn、异步传图切角色、双设备 `STALE_REV`）均为源码静态推导，尚未通过线上压测或新编写的受控并发测试复现。
  2. Apple 端实际重绘频率、滚动掉帧与 `MarkdownDocument` `NSCache` 命中率尚未在真机用 Instruments 实测。
  3. 本文档仅汇总与归档，未新增或执行任何修复与测试。

---

## 七、Wave 7 启动基线校准（`develop @ 9781ad2`）

本节记录 Wave 7 实际启动前对照最新 `develop` 分支完成的校准决策（原始归档报告 `01-mapper-report.md`、`02-reviewer-report.md` 保持原样不改）：

1. **最新代码基线**：`develop` 已从 Wave 6d（`f088edd`）前进 1 个提交到 Wave 6e（`9781ad2`，`fix(wave6e): replace lazy chat stack with windowed sentinel scroll`）。`PigeonKitTests` 共 198 个用例，`MissionChatView.swift` 共 2,891 行（`sendComposer()` 位置顺延至 L1969–2057）。
2. **Wave 7d 滚动红线更新**：评审报告中「保留 `LazyVStack`」的描述已随 Wave 6e 过时。后续 Wave 7d 拆分 `MissionTimelineView` 时，必须完整保留非懒加载窗口 `VStack`（`MissionChatWindowSlice`，默认 25 条 / 步长 25）、`bottomAnchorID` 底部哨兵以及 `MissionChatScrollTests`，**不得退回 `LazyVStack`**。
3. **Wave 7a 双路并行 worktree 边界划分**：
   - **`wave7/7a-1-backend-p0`**：归属 `internal/core/{gates,hub,control,lease,observer}.go`、`internal/adapter/manager.go`（含 `antigravity -> agy` 2 行别名对齐，以及 `gates.go:1255-1265,1649-1685` 事件补齐 `mission_rev`）、`internal/observer/observer.go`、`internal/telemetry/provider.go` 及对应 Go 测试。
   - **`wave7/7a-2-client-sync-p0`**：归属 `internal/core/{sync,commands,ledger}.go`、`apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift`、`apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift`（及 `PigeonKit/Sources/PigeonKit/State/` 下新增纯状态辅助类型）及对应 Go/Swift 测试。
4. **演进顺序与分支策略**：`(7a-1 ∥ 7a-2)` → 合回 `develop` 并验收 → 串行执行 `7b`（先修 `archguard` 与统一引擎能力表）→ 合回 `develop` 并验收 → `(7c ∥ 7d)` → 合回 `develop` 并验收；`main` 保持在 `43e3752` 不动，待 Wave 7 全部完成后统一合入。
