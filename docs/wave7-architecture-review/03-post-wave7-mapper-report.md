已完成全部 5 个模块的只读复测。以下是完整事实报告。

---

# Pigeon Wave 7 结束后架构与代码事实复测

**核查基线**：`a4aed7fa69e6e205b83aa26136099f2c2d60ef8d`（`git describe --exact-match` = `v0.7-wave7`；`git branch --contains HEAD` = `develop` + `main`）✅
**对比旧基线**：`f088edd`（Wave 6d）✅
**执行方式**：严格只读。全程 `GIT_OPTIONAL_LOCKS=0`；仅使用 `git rev-parse/log/diff/cat-file/ls-tree/branch`、`wc`、`grep`、`find`、`awk`、`sed`、`ls`、`sort/uniq/comm`。**未**执行 `go build`/`go test`/`swift test`/`go list`（避免写构建缓存），**未**创建/修改/删除任何文件，**未**执行 `git status`（避免刷新 index）。所有结论均为静态源码事实。

---

## 一、核心指标前后对比表

### 1.1 代码规模

| 指标 | Wave 6d/6e 旧基线 `f088edd` | Wave 7 新基线 `a4aed7f` | 变化 |
|---|---:|---:|---:|
| Go 生产代码 | 30,058 行 / 69 文件 | **31,521 行 / 101 文件** | +1,463 行（+4.9%）/ +32 文件 |
| Swift 生产代码（PigeonKit + PigeonApp） | 20,125 行 / 33 文件 | **21,822 行 / 43 文件** | +1,697 行（+8.4%）/ +10 文件 |
| Go 测试代码 | 24,294 行 / 32 文件 | **32,698 行 / 45 文件** | +8,404 行（+34.6%）/ +13 文件 |
| Swift 测试代码（不含 2 个纯 helper） | 8,656 行 / 12 文件 | **14,510 行 / 19 文件** | +5,854 行（+67.6%）/ +7 文件 |
| 测试代码合计（旧口径） | 32,950 行 | **47,208 行** | +14,258 行（+43.3%） |
| **合计（旧口径）** | **83,133 行** | **100,551 行** | **+17,418 行（+20.9%）** |
| 合计（`wc -l` 全量，含 2 个 Swift helper） | 83,805 行 | 101,223 行 | +17,418 行 |

> 口径说明 ✅：旧文档 `00-summary-and-roadmap.md` 的「83,133」= 生产（30,058 + 20,125）+ 测试 32,950，其中测试口径为「Go 全部 `_test.go` + Swift 排除 `TestSupport.swift`(260) 与 `IntegrationHarness.swift`(412)」。我按同一口径复算旧基线得 32,950，**完全吻合**；新基线同口径为 47,208。旧报告未说明该排除规则，此处补齐。
> 旧基线数据来源：`git ls-tree -r f088edd` + `git cat-file blob` 逐文件 `wc -l`（✅ 亲自核实）；新基线为工作树 `wc -l`（✅ 亲自核实）。

| 指标 | 旧基线 | 新基线 | 变化 |
|---|---:|---:|---:|
| Go 测试函数 `func Test` | 280 | **375** | +95 |
| Swift 测试函数 `func test*` | 194 | **312** | +118 |
| Go `t.Parallel()` | 0 | **0** | 无变化 |
| Go `testing.Short()` | 0 | **0** | 无变化 |
| Go `func TestMain` | 0 | **0** | 无变化 |
| Go 测试 build tag（`//go:build`） | 0 | **0** | 无变化 |
| 最大 Go 单文件 | `core/gates.go` 2,438 | **`observer/providers.go` 1,021** | −57.7% |
| 最大 Swift 单文件 | `MissionChatView.swift` 2,842 | **`State/PigeonStore.swift` 2,350** | −17.3% |
| `go.mod` / `go.sum` blob | `dc9ce6b` / `101c2e7` | **`dc9ce6b` / `101c2e7`** | **字节未变** ✅ |
| Go 直接第三方依赖 | 4 | **4** | 无变化 |
| Swift 第三方包依赖 | 0 | **0** | 无变化 |

### 1.2 引擎触点与守卫

| 指标 | 旧基线 | 新基线 | 变化 |
|---|---:|---:|---:|
| 「新增第 5 个引擎」总触点 | 42 | **32** | **−10（−23.8%）** |
| ├ 必须新增的引擎适配代码 | 8 类 | **8 类** | 无变化 |
| ├ 必须新增的注册表条目 | — | **2**（Go + Swift） | Wave 7b 新增 |
| ├ 仍需修改的 Go 公共编排 | 20 | **18** | −2 |
| ├ 仍需修改的 Swift 公共编排 | 9 | **1** | **−8** |
| └ 策略层 / 冻结测试表 | 5 | **3** | −2 |
| 散落引擎别名表 | Go 5 + Swift 6 = **11** | **Go 1 + Swift 1 = 2** | **−9** |
| `internal/core` 引擎触点 | 0 | **0** ✅ | 保持 |
| `internal/store` 引擎触点 | 0 | **0** ✅ | 保持 |
| archguard 引擎 token 正则覆盖 | 8 个（`neon\|astra\|m4\|dsf\|codex\|agy\|minimax\|magpie`） | **12 个**（+`antigravity\|deepseek\|dsh\|mcode`） | 补齐全部规范 id 与别名 |

### 1.3 跨包底座与 Apple 端

| 指标 | 旧基线 | 新基线 | 变化 |
|---|---:|---:|---:|
| 生产代码 `sql.Open` / `sql.OpenDB` 调用点 | 2（discovery + observer 各 1 套同构实现） | **2**（`rosqlite` + `store` 主库） | 结构改变 |
| `mode=ro&immutable=1` 字面量副本 | 2 | **1**（`rosqlite.go:23`） | −1 |
| discovery/observer 生产直调 `sql.Open` | 各 1 | **各 0** ✅ | 归零 |
| `quota` + `telemetry` aggregator 合计 | 673 行（330 + 343） | **411 行**（204 + 207）+ 共享 `pollcache` 366 行 | 域内 −262 行 |
| `PigeonStore.swift` | 2,181 行 / 44 `@Published` | **2,350 行 / 37 `@Published`** | +169 行 / −7 |
| 零消费者 `@Published` | 7 | **0** ✅ | 全部清除 |
| WS 心跳帧 `@Published` 写入次数（无变化心跳） | 3 | **0** ✅ | −3 |
| WS 心跳帧 `@Published` 写入次数（有状态推进） | 3 | **2** | −1 |
| `MessageRowView.swift` 的 `@ObservedObject` | 1（每行观察完整 store） | **0** ✅ | 归零 |
| `MissionChatView.swift` | 2,842 行 | **713 行** | −74.9% |
| `MarkdownDocument` 所在目录 | `UI/` | **`State/`** ✅ | 已迁出 |
| `MarkdownInlineFormatter` 缓存 | 无 | **有界 NSCache（256 项 / 2 MiB）** ✅ | 新增 |

---

## 二、五个模块逐项事实报告

### 模块 1｜代码规模、包依赖与巨石文件拆分

#### 1.1 包依赖图：仍为严格无环 DAG ✅ 亲自核实

方法：解析每个包**生产文件**（排除 `*_test.go`）的 `import` 块，提取 `pigeon/...` 路径（正则 `"pigeon/[a-z0-9/_-]+"`，覆盖子包）。

| 包 | 内部导入（生产） |
|---|---|
| `internal/store` | **（无）** |
| `internal/protocol` | **（无）** |
| `internal/engine` | **（无）** |
| `internal/rosqlite` | **（无）** |
| `internal/pollcache` | **（无）** |
| `internal/apns` | **（无）** |
| `internal/core` | `protocol`, `store` |
| `internal/discovery` | `engine`, `protocol`, `rosqlite` |
| `internal/quota` | `pollcache`, `protocol` |
| `internal/telemetry` | `engine`, `pollcache`, `protocol` |
| `internal/adapter` | `engine`, `protocol` |
| `internal/observer` | `core`, `engine`, `protocol`, `rosqlite` |
| `internal/uds` | `core`, `protocol` |
| `internal/uds/client` | `protocol` |
| `internal/mcp` | `protocol`, `uds/client` |
| `internal/api` | `core`, `discovery`, `protocol`, `quota`, `telemetry` |
| `cmd/pigeond` | `adapter`, `api`, `apns`, `core`, `discovery`, `engine`, `mcp`, `observer`, `protocol`, `quota`, `store`, `telemetry`, `uds`, `uds/client` |
| `internal/archguard` | **无生产文件**（仅 `archguard_test.go`，3,138 行） |

**拓扑序存在**（叶 → `core` → `discovery`/`quota`/`telemetry` → `adapter` → `observer`/`uds` → `api`/`mcp` → `pigeond`），**无环** ✅。
**叶包 6 个**：`store` / `protocol` / `engine` / `rosqlite` / `pollcache` / `apns`（+ 子包 `uds/client`）。

**关键包的实际导入集合**（✅ 逐文件读取 import 块）：

- **`internal/core`**（28 个生产文件）：仅 `pigeon/internal/protocol` + `pigeon/internal/store`；`hooks.go:22`、`limits.go:6`、`tokens.go:10` 只导入 `protocol`；唯一第三方导入是 `artifact.go:16` 的 `golang.org/x/sys/unix`。
- **`internal/store`**（11 个生产文件）：仅 stdlib + `store.go:17` 的 `_ "modernc.org/sqlite"`（空白导入）。**零 `pigeon/...` 导入**。
- **`internal/protocol`**（8 个生产文件）：仅 stdlib（`json.go`、`parse.go`、`sync.go`、`types.go` 有 import 块；`card.go`、`telemetry.go`、`workspace.go` 无 import）。**零 `pigeon/...` 导入**。
- **`internal/engine`**（1 个生产文件）：`engine.go:11` `import "strings"` —— **stdlib-only 零依赖叶包** ✅（与 `engine.go:6-8` 注释一致）。
- **`internal/rosqlite`**（1 个生产文件）：`rosqlite.go:8-14` = `database/sql`、`net/url`、`path/filepath`、`_ "modernc.org/sqlite"`。
- **`internal/pollcache`**（1 个生产文件）：`pollcache.go:11-15` = `context`、`sync`、`time` —— **stdlib-only**。

> ⚠️ 文档偏差：`docs/current-state.md:141` 称 `internal/core`「只依赖 protocol 与 store」。就**内部包**而言准确；但 `core/artifact.go:16` 还导入第三方 `golang.org/x/sys/unix`。措辞可精确化为「内部包只依赖 protocol 与 store，另有 1 个第三方 `golang.org/x/sys/unix`」。

#### 1.2 旧报告 §1 的 8 个 Go 热点文件：5 个已拆、3 个未拆 ✅ 亲自核实

| 旧热点文件 | 旧行数 | 现状 | 新文件清单（行数） |
|---|---:|---|---|
| `internal/core/gates.go` | 2,438 | **已删除**（`git diff` 标记 `D`） | `dispatch_cmd.go` 605、`handoff_proposal.go` 654、`elevated_retry.go` 302、`execution_lifecycle.go` 633、`workspace.go` 354、`hooks.go` 105 = **6 文件 / 2,653 行** |
| `internal/discovery/discovery.go` | 2,193 | **已删除**（`D`） | `projects.go` 813、`scanner.go` 353、`dsh.go` 326、`codex.go` 217、`agy.go` 191、`sqlite_helpers.go` 181、`mcode.go` 113、`matcher.go` 108 = **8 文件 / 2,302 行** |
| `cmd/pigeond/main.go` | 1,208 | 保留为 86 行入口 | `admin.go` 573、`serve.go` 359、`roles_wiring.go` 143、`role_refresh.go` 102、`shutdown.go` 93、`main.go` 86、`apns_preview.go` 82、`mcp.go` 51 = **8 文件 / 1,489 行** |
| `internal/adapter/manager.go` | 1,078 | 保留为 390 行 | `manager.go` 390、`execute.go` 357、`run_sink.go` 313、`attachments.go` 88、`lease_renew.go` 53 = **5 文件 / 1,201 行** |
| `internal/store/queries.go` | 885 | 保留为 21 行共享基座 | `queries.go` 21、`queries_mission.go` 296、`queries_gate_op.go` 198、`queries_session_msg.go` 177、`queries_workspace_lease.go` 163、`queries_control_event.go` 89 = **6 文件 / 944 行** |
| `internal/observer/providers.go` | 1,042 | **未拆分**（1,021 行，仅 −21） | — |
| `internal/observer/history.go` | 798 | **未拆分、未修改**（798 行，**blob 与 `f088edd` 完全一致**，未出现在 `git diff --name-status` 中） | — |
| `internal/api/server.go` | 964 | **未拆分、未修改**（964 行，**blob 与 `f088edd` 完全一致**，未出现在 `git diff --name-status` 中） | — |

**旧报告 §3.2 的 3 个 Swift 热点文件**：

| 旧热点文件 | 旧行数 | 现状 | 新文件清单（行数） |
|---|---:|---|---|
| `UI/MissionChatView.swift` | 2,842 | 保留为 **713 行** | `MissionComposerView.swift` 1,322、`MissionTimelineView.swift` 343、`MessageRowView.swift` 603、`MissionHeaderView.swift`（新）、`MissionTelemetryPopover.swift`（新）、`MissionChatView.swift` 713 |
| `Models/PigeonModels.swift` | 1,813 | **未拆分**（1,815 行，仅 +2；`git diff` 显示 62 行变更） | — |
| `UI/MarkdownMessageView.swift` | 1,469 | 保留为 **633 行** | `State/MarkdownDocument.swift` 891（**从 `UI/` 迁出**）+ `UI/MarkdownMessageView.swift` 633 |

#### 1.3 最大单文件 Top 10 ✅ 亲自核实

**Go 生产（Top 10）**

| # | 文件 | 行数 |
|---:|---|---:|
| 1 | `internal/observer/providers.go` | 1,021 |
| 2 | `internal/api/server.go` | 964 |
| 3 | `internal/adapter/agy.go` | 865 |
| 4 | `internal/discovery/projects.go` | 813 |
| 5 | `internal/observer/history.go` | 798 |
| 6 | `internal/apns/client.go` | 782 |
| 7 | `internal/adapter/catalog.go` | 769 |
| 8 | `internal/core/hub.go` | 749 |
| 9 | `internal/core/handoff_proposal.go` | 654 |
| 10 | `internal/core/artifact.go` | 646 |

（#11 `core/execution_lifecycle.go` 633、#12 `telemetry/provider.go` 620、#13 `core/dispatch_cmd.go` 605、#14 `cmd/pigeond/admin.go` 573、#15 `core/sync.go` 570）

**Swift 生产（Top 10）**

| # | 文件 | 行数 |
|---:|---|---:|
| 1 | `State/PigeonStore.swift` | 2,350 |
| 2 | `Models/PigeonModels.swift` | 1,815 |
| 3 | `UI/MissionComposerView.swift` | 1,322 |
| 4 | `UI/PairingConnectionView.swift` | 1,015 |
| 5 | `UI/RoleManagementView.swift` | 993 |
| 6 | `UI/WorkspaceBindingView.swift` | 992 |
| 7 | `State/MarkdownDocument.swift` | 891 |
| 8 | `UI/WorkspaceFilePreviewSheet.swift` | 799 |
| 9 | `UI/MissionChatView.swift` | 713 |
| 10 | `UI/Components.swift` | 693 |

#### 1.4 `internal/core` 6 文件拆分：锁契约与 Tx 可见性 ✅ 亲自核实

**`h.cmdMu` 契约保留** ✅

- `internal/core/commands.go:99-100`：`h.cmdMu.Lock()` / `defer h.cmdMu.Unlock()` —— **行号与旧基线完全一致**。
- `commands.go:105-136` 的 14 分支 `switch cmd.Action` 全部在临界区内；`commandUpsertWorkspace`（`:127`）、`commandDeleteWorkspace`（`:129`）、`commandDispatch`（`:113` → `commands.go:459-461` → `dispatchCommand`）、`commandDecide`（`:115` → `commands.go:463-465` → `decideCommand`）。
- 6 个拆分文件各自在头部注释中**显式声明**该契约：`dispatch_cmd.go:6,12`、`handoff_proposal.go:10`、`elevated_retry.go:10`、`execution_lifecycle.go:12`、`workspace.go:7,10`、`hooks.go:10`（均写明「`commands.go:99 h.cmdMu` serializes … command handlers in this file assume the caller already holds it and never re-acquire it」）。
- `cmdMu` 在 core 生产代码中的全部出现：`commands.go:99,100`、`devices.go:236,237,282,283,316,317`、`hub.go:55,57`（定义）+ 6 个文件的注释。**6 个拆分文件内 `cmdMu` 实际加锁次数为 0**（只出现在注释），与「assume the caller already holds it」一致 ✅。

**8 个 `*Tx` 包内可见性保留** ✅（全部小写未导出，且均在 `h.st.Write` 闭包内被调用）

| Tx helper | 定义 | 调用点 |
|---|---|---|
| `insertHandoffGateTx` | `handoff_proposal.go:240` | `handoff.go:223`、`handoff_proposal.go:412` |
| `ensureHandoffRunBudgetTx` | `handoff_proposal.go:304` | `handoff_proposal.go:409` |
| `elevatedRetryRunTx` | `elevated_retry.go:50` | `elevated_retry.go:182` |
| `validateDispatchAttachmentsTx` | `dispatch_cmd.go:83` | `dispatch_cmd.go:260` |
| `dispatchWorkspaceBindingTx` | `dispatch_cmd.go:474` | `dispatch_cmd.go:264` |
| `updateDispatchOperationTx` | `execution_lifecycle.go:75` | `:226`、`:405`、`:492` |
| `finishExecutionSessionTx` | `execution_lifecycle.go:95` | `:294`、`:402` |
| `storeExecutionMessageDoneTx` | `execution_lifecycle.go:372` | `:442`、`:485` |

**是否新增未受锁保护的命令入口** ✅ **无**

- 全部 14 个 `command*` 方法（`commands.go:143,216,338,417,459,463,472`、`missions.go:26,95,198`、`roles.go:129,236`、`workspace.go:174,262`）在全仓**仅**由 `commands.go:105-136` 的 `cmdMu` 临界区 switch 调用（跨文件 grep 确认无其它调用点）。
- 相对 `f088edd`，`Hub` 新增的导出方法**仅 2 个**：`RenewLease`（`lease.go:137`）与 `RenewWorkspaceLease`（`workspace.go:340`，是前者的薄封装）。二者是租约 API，不属于命令入口；`AcquireLease`/`ReleaseLease`/`CheckLease` 在旧基线同样不持 `cmdMu`。
- `devices.go:236/282/316` 的 `RevokeDevice`/`DeleteRevokedDevice`/`PruneRevokedDevices` 自行加 `cmdMu`，不经过 `Call`，无重入风险。

**拆分区块映射**（6 文件 vs 旧报告 B1–B11）✅
`hooks.go`=B1；`workspace.go`=B2+B9；`handoff_proposal.go`=B3+B5；`elevated_retry.go`=B4；`dispatch_cmd.go`=B6+B7；`execution_lifecycle.go`=B8+B10+B11。与旧报告建议切点（`B1+B2 / B3+B5 / B4 / B6+B7 / B8–B11`）唯一差异是 B2 归入 `workspace.go` 而非 `hooks.go`。

#### 1.5 其余 4 包拆分：无跨文件循环、无职责错位 ✅ 亲自核实

- **无重复顶层声明**：对 `internal/core`、`internal/discovery`、`internal/adapter`、`cmd/pigeond`、`internal/store`、`internal/observer`、`internal/api` 逐包提取 `^func`/`^type` 名称并 `sort | uniq -d`，**7 个包全部为空**（无重复定义）。
- **无跨文件循环**：Go 同包内不存在 import 循环；且 7 个包的生产文件均无任何 `pigeon/...` 自指导入（`internal/engine` 的 `engine -> engine` 命中经复核为注释文本，非 import）。
- **adapter 职责归属清晰** ✅：`manager.go` 持 `Manager`/`ManagerOptions`/`runHandle`/`HandleDispatch`/`CancelAll`/`CancelMission`/`RequestDrain`/`HasActiveDispatch`/`normalizeProviderKind`；`execute.go:25` 持 `execute`、`:277` `activeConflictLocked`、`:310` `runSafely`、`:347` `unsupportedEngineMessage`；`run_sink.go:25` 持 `runSink` 类型及其全部 `EventSink` 方法 + `:304` `truncateUTF8Bytes`；`attachments.go:23,30,37` 持 3 个 resolver/provider 接口 + `:56` `materializeAttachmentDir`；`lease_renew.go:19` 持 `renewLease`。
  - ⚠️ **轻微职责错位 1 处**：`lease_renew.go:46` 的 `reportFailure`（通用失败上报）放在「租约续期」文件内，与该文件声明职责不符。属纯组织问题，无行为影响。
- **store 拆分** ✅：`queries.go:1-7` 注释声明「Every domain method lives in `queries_*.go`, split from the baseline `queries.go` with byte-identical SQL literals」；5 个 `queries_*.go` 各自声明 Q 区块归属（Q1/Q10、Q2/Q3/Q4/Q13、Q5/Q6/Q7、Q8/Q9、Q11/Q12）。
  - ⚠️ 旧报告指出的 `GetWorkspace`/`ListWorkspaces` 纯别名冗余**仍存在**：`queries_workspace_lease.go:1-2` 注释明确「including the GetWorkspace and ListWorkspaces aliases」。
- **discovery 拆分** ✅：8 文件按「分引擎文件 + `scanner.go`/`projects.go`/`matcher.go`/`sqlite_helpers.go`」组织，与 `docs/current-state.md:147` 声明一致。

---

### 模块 2｜「新增第 5 个引擎」触点矩阵复测 & 别名残留扫描

#### 2.1 全仓别名字面量扫描 ✅ 亲自核实

**Swift 生产代码：9 个 token 全部只出现在 `State/EngineRegistry.swift`** ✅

| token | 命中（Swift 生产） |
|---|---|
| `antigravity` | `EngineRegistry.swift:42,45` |
| `deepseek-flash` | `EngineRegistry.swift:78,81` |
| `deepseek` | `EngineRegistry.swift:78,81` |
| `minimax-code` | `EngineRegistry.swift:96,99` |
| `minimax` | `EngineRegistry.swift:96,99` |
| `dsf` | `EngineRegistry.swift:78,81` |
| `mcode` | `EngineRegistry.swift:95,99` |
| `dsh` | `EngineRegistry.swift:77,81` |
| `m4` | `EngineRegistry.swift:96,99` |

规范名 `"agy"` / `"codex"` 在 Swift 生产中仅剩：`EngineRegistry.swift:41,45,59,63,179`（注册表自身 + `effortOptions` 的 agy `omitempty` 特判）与 `UI/WorkspaceBindingView.swift:213,373,801,880,882`（见 2.3）。

**Go 生产代码：别名 token 已全部脱离公共编排** ✅

| token | 命中（Go 生产，排除 `internal/engine/engine.go`） | 性质 |
|---|---|---|
| `antigravity` | `discovery/agy.go:33`、`discovery/projects.go:227`、`observer/providers.go:110,114`、`adapter/agy.go:412`、`telemetry/agy.go:35` | **全部是文件系统路径段**（`.gemini/antigravity/...`），非别名表 |
| `deepseek` | `quota/deepseek.go:21` `defaultDeepSeekProvider = "deepseek"` | 额度 Provider 自身 id（见 2.4 偏差） |
| `deepseek-flash` | **0** | ✅ |
| `minimax` | `quota/minimax.go:23` `defaultMiniMaxProvider = "minimax"` | 同上 |
| `minimax-code` | **0**（`adapter/mcode.go:43` 的 `".minimax-code"` 是路径段） | ✅ |
| `dsf` | `telemetry/dsh.go:27`（**注释**） | ✅ |
| `m4` | `telemetry/mcode.go:16`（**注释**） | ✅ |

**结论**：旧基线的「Go 5 份 + Swift 6 份 = 11 份散落别名表」已收敛为 **Go 1 份（`internal/engine/engine.go:37-110`）+ Swift 1 份（`State/EngineRegistry.swift:39-112`）= 2 份** ✅。

#### 2.2 旧报告 §2.2 的 Go 20 处公共编排：逐项复测 ✅ 亲自核实

| # | 旧触点 | 新状态 | 依据 |
|---:|---|---|---|
| 1 | `adapter/manager.go` `normalizeProviderKind` 别名表 | **✅ 已消除** | `manager.go:161-163` → `return engine.Normalize(kind)` |
| 2 | `adapter/manager.go` `unsupportedEngineMessage` 双 switch | **✅ 已消除** | 迁至 `execute.go:347-357`，显示名走 `engine.Lookup(normalized)`（`:353-355`） |
| 3 | `ManagerOptions.AgyProxyURL` 引擎专属配置 | **❌ 仍存在** | `manager.go:69`、`execute.go:163`、`catalog.go:33,255`、`serve.go:170,177` |
| 4 | `catalog.go` `scan` 硬编码 4 项切片 | **⚠️ 部分收敛** | `catalog.go:223` 改为 `specs := engine.All()`（顺序来自注册表），但 `:226-237` 仍是硬编码 `switch spec.ID` 4 个 case |
| 5 | `catalog.go` `CatalogOptions`/`catalogOptions` | **❌ 仍存在** | `catalog.go:31-39`（`AgyBin`/`AgyProxyURL`/`CodexCachePath`/`MiniMaxConfigPath`）、`:89-105`（默认值） |
| 6 | `catalog.go` `cachedAgyModels`/`ResolveAgyModelVariant` | **❌ 仍存在** | `catalog.go:405`、`:457-492`；装配于 `serve.go:181` |
| 7 | `main.go` serve flags | **❌ 仍存在** | `serve.go:47-65`（4 个 `--*-bin` + 5 个路径 flag + `--agy-proxy`） |
| 8 | `main.go` `buildQuotaEntriesFromRoles` switch | **⚠️ 部分收敛** | 别名走 `roles_wiring.go:69` `engine.Lookup(kind)` ✅；但 `:80-89` 仍硬编码 `switch spec.ID` 4 case |
| 9 | `main.go` `buildTelemetryEntriesFromRoles` switch | **⚠️ 部分收敛** | 别名走 `roles_wiring.go:118` `engine.Lookup` ✅；`:128-139` 仍硬编码 switch。**旧基线的「额度认 `deepseek`/`minimax`、遥测不认」不一致已修复** ✅ |
| 10 | `main.go` `defaultRoleSeeds` 用旧别名 `dsf`/`m4` | **✅ 已消除** | `roles_wiring.go:22,27,32,37` 改用规范 id `agy`/`codex`/`dsh`/`mcode` |
| 11 | `discovery.go` `Discover` providers 切片 | **❌ 仍存在** | `scanner.go:140-147`（4 项 `[]func(...)`） |
| 12 | `discovery.go` `DiscoverProjects` 5 次 collector | **❌ 仍存在** | `projects.go:126-131` |
| 13 | `discovery.go` `Options`/`defaultPath` | **❌ 仍存在** | `scanner.go:29-39`（7 个引擎专属路径字段）、`:98-106` |
| 14 | `discovery.go` `workspaceMatcher.hint` / 项目名 rank | **⚠️ 部分收敛** | `matcher.go:45,71` 走 `engine.Normalize` ✅（`hint("mcode","m4")` 简化为 `mcode.go:61` `match.hint("mcode")`）；但 `projects.go:211,215,303,311,443,497,612` 的 `nameRank`/`providers[]` 仍硬编码 |
| 15 | `observer/providers.go` `normalizeProviderKind` 4 引擎别名表 | **✅ 已消除** | `providers.go:163-169` → `engine.Lookup(kind)`，未知仍返回 `""`（行为保持） |
| 16 | `observer/providers.go` `providerResolver.snapshot` switch | **❌ 仍存在** | `providers.go:199-210`（4 case + default） |
| 17 | `observer/providers.go` `ProviderPaths`/`defaultProviderPaths` | **❌ 仍存在** | `providers.go:44-51`、`:103-121`、`:123-149` |
| 18 | `observer/history.go` `resolveHistorySource`/`history` 两处 switch | **❌ 仍存在** | `history.go:220-237`、`:287-292`、`:294-308`（共 3 处 switch） |
| 19 | `telemetry/provider.go` `canonicalTelemetryProvider` | **✅ 已消除** | `provider.go:47-49` → `return engine.Normalize(name)` |
| 20 | `api/server.go` `missionSessionRef` | **❌ 仍存在** | `server.go:490-505`（硬编码去 `.jsonl`/`.zstd`/`session-` + 截 12 rune）；`internal/api` **不导入 `engine`** |

**统计**：✅ 已消除 **5** 处、⚠️ 部分收敛 **4** 处、❌ 仍存在 **11** 处。

#### 2.3 旧报告 §2.3 的 Swift 9 处：逐项复测 ✅ 亲自核实

| # | 旧触点 | 新状态 | 依据 |
|---:|---|---|---|
| 1 | `ComposerRouting.isExecutionEngineReady` 白名单 | **✅ 已消除** | `ComposerRouting.swift:53` → `EngineRegistry.isExecutionReady(providerKind)` |
| 2 | `HumanPresentation.quotaProviderDisplayName` | **✅ 已消除** | `HumanPresentation.swift:263` → `EngineRegistry.lookup(provider)` |
| 3 | `PigeonStore.engineCatalogEntry(for:)` 别名映射 | **✅ 已消除** | `PigeonStore.swift:1970` → `EngineRegistry.lookup(key)` |
| 4 | `PigeonModels.providerLabel` 4 规范名 switch | **✅ 已消除** | `PigeonModels.swift:796` → `EngineRegistry.lookup(provider)` |
| 5 | effort `provider == "agy"` 特判（**两文件重复**） | **✅ 已消除** | 收敛为 `EngineRegistry.swift:179` 单处；消费方 `PigeonModels.swift:439,452` 与 `MissionComposerView.swift:118` |
| 6 | `BindSessionSheet.canonicalBindEngine`/`bindEngineToolName` | **✅ 已消除** | `BindSessionSheet.swift:4` `EngineRegistry.normalize`、`:16` `EngineRegistry.lookup` |
| 7 | `RoleManagementView.roleEngineOptions`/`roleEngineLabel`/`known` | **✅ 已消除** | `RoleManagementView.swift:6,8,425,426,509,511` 全部走 `EngineRegistry` |
| 8 | `WorkspaceBindingView` `providerHints["agy"]` | **❌ 仍存在** | `WorkspaceBindingView.swift:213,373,801,880,882`（agy 专属「Antigravity 项目」hint 表单） |
| 9 | archguard 策略层 | **⚠️ 已升级但仍需手动维护** | `archguard_test.go:157` `harnessModelTokenRE` 覆盖 12 个 token；新引擎名**必须**手动加入该正则，否则 core/store 引擎中立守卫漏检 |

`EngineRegistry` 在 Swift 生产中的消费点共 **15 处 / 8 个文件** ✅。

#### 2.4 重新计算「新增第 5 个引擎」总触点 ✅ 亲自核实

| 类别 | 数量 | 明细 |
|---|---:|---|
| **A. 必须新增的引擎专属适配代码** | **8 类** | ① `internal/adapter/<engine>.go`（`Runner`）② `catalog.go` 的 `scan<Engine>` ③ `internal/discovery/<engine>.go` 的 `discover<Engine>` ④ 同文件的 `collect<Engine>Projects` ⑤ `observer/providers.go` 的 `<engine>Snapshot` ⑥ `observer/history.go` 的 `parse<Engine>History` ⑦ `internal/telemetry/<engine>.go` ⑧ `internal/quota/<engine>.go` |
| **B. 必须新增的注册表条目**（Wave 7b 新增） | **2** | `internal/engine/engine.go:37-110`、`State/EngineRegistry.swift:39-112` |
| **C. 仍需修改的 Go 公共编排** | **18** | `catalog.go:226-237`、`catalog.go:31-39`、`catalog.go:89-105`、`manager.go:69`+`execute.go:163`（条件性）、`roles_wiring.go:80-89`、`roles_wiring.go:128-139`、`serve.go:47-65`、`serve.go:165-182`、`scanner.go:29-39`、`scanner.go:140-147`、`projects.go:126-131`、`providers.go:44-51`、`providers.go:103-121`、`providers.go:123-149`、`providers.go:199-210`、`history.go:220-237`、`history.go:287-308`、`api/server.go:490-505`（条件性） |
| **D. 仍需修改的 Swift 公共编排** | **1** | `WorkspaceBindingView.swift:213,373,801,880,882`（仅当新引擎需要项目 hint） |
| **E. 策略层 / 冻结测试表** | **3** | `archguard_test.go:157`（token 正则）、`engine_test.go:19-94`（Go 冻结表）、`EngineRegistryTests.swift:84`（Swift 冻结表） |
| **总计** | **32** | 旧基线 42 → **−10（−23.8%）** |

**`internal/core` 与 `internal/store` 是否确为 0 触点** ✅ **是，亲自核实**

- 对 `internal/core` + `internal/store` 全部生产文件执行大小写不敏感正则 `antigravity|deepseek|minimax|\bdsf\b|\bdsh\b|\bmcode\b|\bm4\b|\bagy\b|\bcodex\b`：**0 命中** ✅
- `internal/core/roles.go:21` `roleEnginePattern = ^[a-z0-9._-]{1,32}$` —— **无引擎白名单** ✅
- `internal/store/schema.go:230` `provider_kind TEXT NOT NULL DEFAULT ''` —— 自由文本，无枚举约束 ✅
- archguard 双向守卫：`checkEngineImportIsolation`（`archguard_test.go:1184-1194`）+ `TestINV1EngineNeutralPackagesNeverImportEngine`（`:1277-1290`，覆盖 `core`/`store`/`protocol`/`mcp`/`apns`）+ `checkHarnessModelTokens`（`:159-170`）；另有 `engine_test.go:300` `TestCoreAndStoreDoNotImportEngine` 独立复核。

#### 2.5 Go `engine.go` ↔ Swift `EngineRegistry.swift` 16 字段 1:1 核对 ✅ 亲自核实

**字段数与顺序**：`engine.go:15-32` 的 `Spec` 与 `EngineRegistry.swift:6-23` 的 `EngineSpec` 均为 **16 个字段，顺序完全一致**：
`ID/id` → `Aliases/aliases` → `DisplayName/displayName` → `ToolName/toolName` → `HintKeys/hintKeys` → `CanExecute` → `CanQuota` → `CanTelemetry` → `CanDiscover` → `CanObserve` → `SupportsModel` → `SupportsEffort` → `SupportsImages` → `SupportsResume` → `SupportsStreamJSON` → `SupportsAddDir` ✅

**引擎顺序**：两侧均为 `agy, codex, dsh, mcode` ✅（`engine.go:34-36` 注明「Order is load-bearing」；`EngineRegistry.swift:34-35` 同）。

**逐项值核对（4 引擎 × 16 字段 = 64 项，全部一致）** ✅

| 字段 | agy | codex | dsh | mcode |
|---|---|---|---|---|
| id | `agy` | `codex` | `dsh` | `mcode` |
| aliases | `["antigravity"]` | `nil` / `[]` | `["dsf","deepseek","deepseek-flash"]` | `["m4","minimax","minimax-code"]` |
| displayName | `Antigravity` | `Codex` | `DSF` | `MiniMax` |
| toolName | `Antigravity CLI` | `Codex CLI` | `DSF (dsh)` | `MiniMax (mcode)` |
| hintKeys | `["agy","antigravity"]` | `["codex"]` | `["dsh","dsf","deepseek","deepseek-flash"]` | `["mcode","m4","minimax","minimax-code"]` |
| canExecute/Quota/Telemetry/Discover/Observe | 全 `true` | 全 `true` | 全 `true` | 全 `true` |
| supportsModel | `true` | `true` | **`false`** | `true` |
| supportsEffort | `true` | `true` | **`false`** | `true` |
| supportsImages/Resume/StreamJSON | `true` | `true` | `true` | `true` |
| supportsAddDir | `true` | `true` | `true` | **`false`** |

**归一化语义**：`engine.Normalize`（`engine.go:115-132`）与 `EngineRegistry.normalize`（`:136-142`）行为一致（trim + lowercase、未知返回归一化原串、空返回空）；`engine.Lookup`（`:137-154`）与 `EngineRegistry.lookup`（`:147-153`）一致（未知返回零值/`nil`）。

**两处需记录的细节**：

1. ⚠️ **潜在语义差异（当前无影响）**：Swift `byKey`（`EngineRegistry.swift:123-131`）以 `[spec.id] + spec.aliases + spec.hintKeys` 建索引，Go `Normalize`/`Lookup`（`engine.go:120-130,142-152`）只匹配 `ID` + `Aliases`。当前 4 引擎的 `hintKeys ⊇ {id} ∪ aliases`，两侧解析集合**完全相同**（已逐项验证）；但若未来向 `hintKeys` 加入一个既非 id 也非别名的键，Swift 会解析而 Go 不会。
2. ⚠️ **跨语言一致性无机械守卫**：`grep -rln 'EngineRegistry.swift' internal apple/.../Tests` **零命中** —— 没有任何测试同时读取 Go 与 Swift 两侧引擎表。一致性仅靠两份手工维护的冻结表（Go `engine_test.go:19-94` `expectedMatrix()`、Swift `EngineRegistryTests.swift:84` `testEngineMatrixMatchesFrozenContract`）各自断言自己的注册表。若只更新 Go 的 `registry` + `expectedMatrix` 而完全忘记 Swift，**不会有任何测试失败**。这与 `report_done_fixtures.json` 的跨端共享夹具形成对比。

---

### 模块 3｜跨包重复底座收敛复测

#### 3.1 `sql.Open` / `sql.OpenDB` 全仓扫描 ✅ 亲自核实

**生产代码仅 2 处**：

| 位置 | 用途 |
|---|---|
| `internal/rosqlite/rosqlite.go:25` `sql.Open("sqlite", dsn)` | **唯一 immutable 只读打开器** |
| `internal/store/store.go:82` `sql.Open(DriverName, u.String())` | Hub 主库（可写，WAL），不同关注点 |

- `internal/discovery` 生产：**0 处** `sql.Open` / `sql.OpenDB` ✅
- `internal/observer` 生产：**0 处** `sql.Open` / `sql.OpenDB` ✅
- 测试中的 `sql.Open`（`rosqlite_test.go:13`、`discovery_test.go:39`、`observer_test.go:207,362,492`）为夹具建库，archguard 明确允许（`archguard_test.go:2550-2556`）。

**`internal/rosqlite` 复用覆盖面** ✅

- API 面：`rosqlite.go:16-32` **仅暴露 1 个符号** `OpenImmutable(path string) (*sql.DB, error)`；DSN 固定 `RawQuery: "mode=ro&immutable=1"`（`:23`），并 `SetMaxOpenConns(1)`（`:29`）+ `SetMaxIdleConns(1)`（`:30`）。
- 生产导入方**仅 2 个文件**：`internal/discovery/sqlite_helpers.go:13`、`internal/observer/providers.go:20`。
- 两个包内各自保留 2 行薄委托：`discovery/sqlite_helpers.go:20-22` `openImmutableSQLite` → `rosqlite.OpenImmutable`；`observer/providers.go:320-322` `openObservedSQLite` → `rosqlite.OpenImmutable`。
- 调用点共 **9 处**（与旧基线覆盖面一致）：discovery 5 处（`agy.go:92`、`mcode.go:25`、`projects.go:249,333,566`）、observer 4 处（`providers.go:362,930`、`history.go:248,741`）。
- `mode=ro&immutable=1` 字面量全仓生产**仅 1 处**（`rosqlite.go:23`）；旧基线的 `readOnlySQLiteSuffix`（discovery）与 `observedSQLiteSuffix`（observer）两份已删除 ✅。
- archguard 机械守卫：`checkSQLiteDelegation`（`archguard_test.go:568,570`，生产禁止直调 `sql.Open`/`sql.OpenDB`，必须委托 `rosqlite.OpenImmutable`）+ `checkRosqliteBoundary`（`:974-980`，断言 rosqlite 恰好 1 个 `sql.Open`、0 个 `sql.OpenDB`）+ `checkSQLiteDelegation("observer", files, "openObservedSQLite")`（`:1269`）。

#### 3.2 `quota/aggregator.go` vs `telemetry/aggregator.go` ✅ 亲自核实

| | 旧基线 | 新基线 |
|---|---:|---:|
| `internal/quota/aggregator.go` | 330 行 | **204 行** |
| `internal/telemetry/aggregator.go` | 343 行 | **207 行** |
| 域内合计 | 673 行 | **411 行**（−262，−38.9%） |
| 共享引擎 `internal/pollcache/pollcache.go` | — | **366 行**（新增） |

**旧报告的「9 个同名方法镜像双胞胎」现状**：

- **已迁入 `pollcache` 单份**（旧 9 个中的 4 个）：`initialCacheEntry`（`pollcache.go:170`）、`refreshAll`（`:246`）、`refreshOne`（`:262`）、`apply`（`:286`）；连同 `Snapshot`（`:328`）、`Entries`（`:348`）、`Config`（`:362`）、代际失效（`:112-113,186-187,292-294`）、stale 回退（`:314-319`）、超时快照（`:281`）全部单份。
- **两域仍同名但已是 1–3 行薄委托**（5 个公开方法）：`NewAggregator`（quota `:41` / telemetry `:43`）、`Reconfigure`（`:52` / `:54`）、`Start`（`:59` / `:61`）、`Refresh`（`:65` / `:67`）、`Snapshot`（`:71` / `:73`）。
- **仍完全重复的 2 个小函数**：`providerUnconfigured`（quota `:88-91` / telemetry `:90-93`，**字节相同**）与 `xxxEngineEntries` 适配器（quota `:77-86` / telemetry `:79-88`，仅类型参数不同）。
- **必须保留的域策略**：两侧各实现 `Rules[T]` 的 15 个方法（quota `:96-204` / telemetry `:98-207`），语义确实不同（quota 超时 15s/15s、telemetry 10s/15s；`Classify` 中 telemetry 把 `Stale` 也判为 `ClassHealthy`（`:153`）；`Copy` 中 telemetry 需深拷贝 `ContextUsedPercent` 指针（`:202-205`）；telemetry 额外调 `applyHealth`）。
- **行级重复度**（把 `quota`/`telemetry` token 归一化后 `comm -12`）：quota 142 个非空唯一行、telemetry 146 个，**交集 96 行**。但其中绝大部分是 Go 语法样板（函数签名、`}`、结构体字段），**真正的算法重复只剩 `providerUnconfigured` 与 `xxxEngineEntries`**。

**`internal/pollcache` 契约** ✅：`pollcache.go:1-8` 声明 stdlib-only 叶包（实测导入仅 `context`/`sync`/`time`）；`Snapshot` 永不调用 Provider（`:326-344`）；`Rules[T]` 15 方法（`:57-73`）全部要求纯函数（`:54-56`）。archguard 守卫：`checkPollcacheBoundary`（`archguard_test.go:996-1033`）+ `checkPollcacheImporters`（`:1035-1043`，仅 quota 与 telemetry 可导入）+ `TestPollcacheBoundaryIsStdlibOnly`（`:2880`）。

#### 3.3 旧报告 §2.4 的 P2 项现状盘点 ✅ 亲自核实

| P2 项 | 旧基线副本数 | 新基线副本数 | 依据 |
|---|---:|---:|---|
| **zstd 寻路与解压** | 4 | **4（未变）** | `discovery/dsh.go:154` `lookPathZstd`（手写扫 PATH，archguard 禁 `os/exec`）+ `:187` `os.StartProcess`；`observer/providers.go:825-845` `zstdBinary`（覆盖路径→`exec.LookPath`→固定 4 档）；`observer/history.go:231,657-658` 复用 `zstdBinary` 但解压另写；`telemetry/dsh.go:51,78,175-176`（可注入 `command`/`lookPath`） |
| **JSONL 正/逆向扫描** | 9 | **9（未变）** | `discovery/codex.go:62,104,155`、`discovery/dsh.go:216`、`observer/providers.go:222,289`、`observer/history.go:313`、`telemetry/provider.go:394`、`quota/codex.go:176`（`latestRateLimits` 尾部 `ReadAt` 逆扫） |
| **截断语义** | 7 + 4 短引用 = 11 | **11（未变，无新增）** | `core/dispatch_cmd.go:104` `summarizeText`、`:113` `truncatedUTF8`、`:124` `redactedSessionRef`、`core/hub.go:248` `truncatePushPreviewSource`、`apns/client.go:328` `truncatePushPreviewRunes`、`discovery/scanner.go:228` `shortSessionRef`、`observer/history.go:181` `truncateHistoryContent`、`adapter/adapter.go:342` `truncateRunes`、`adapter/run_sink.go:304` `truncateUTF8Bytes`（旧 `manager.go:1069` 迁来）、`api/server.go:490` `missionSessionRef`、`telemetry/provider.go:582` `shortUUIDRef` |
| **家目录展开** | 5 | **未收敛（13 个 `os.UserHomeDir()` 调用点 + 2 个 helper）** | helper：`quota/deepseek.go:293` `expandHomePath`（唯一支持 `~`）、`telemetry/provider.go:357` `defaultHomePath`；裸调用点：`discovery/scanner.go:60`、`observer/providers.go:104`、`adapter/agy.go:363,408`、`adapter/catalog.go:116,124`、`adapter/mcode.go:39`、`quota/minimax.go:168`、`quota/deepseek.go:69,297`、`telemetry/provider.go:358`、`cmd/pigeond/roles_wiring.go:55` |
| **`NO_PROXY` 基线字面量** | 3 | **3（未变，无新增）** | `adapter/adapter.go:24` `noProxyValue`、`quota/agy.go:17` `noProxyBaseline`、`cmd/pigeond/main.go:10` `noProxyValue` —— 三处字面量均为 `"localhost,127.0.0.1,::1,*.local"` |
| `walkCandidates` | 2 | **2（未变）** | `discovery/scanner.go:327`、`telemetry/provider.go:331` |
| `isUUID` | 2 | **2（未变）** | `discovery/scanner.go:209`、`telemetry/provider.go:603` |
| 短会话引用规则 | 4 套 | **4 套（未变）** | `discovery/scanner.go:228`、`telemetry/provider.go:582`、`api/server.go:490`、`core/dispatch_cmd.go:124` |
| 未集成占位 Provider | 2 | **2（未变）** | `quota/quota.go:21` `EmptyProvider`、`telemetry/provider.go`（`telemetry.EmptyProvider`，由 `roles_wiring.go:120` 引用） |

**结论**：`rosqlite`（只读 SQLite）与 `pollcache`（Aggregator 底座）两项 P1 收敛已落地；**P2 五项（zstd / JSONL / 截断 / 家目录 / NO_PROXY）全部未动，且确认无新增副本** ✅。

---

### 模块 4｜Apple 端 `PigeonKit` 状态扇出与视图复测

#### 4.1 `PigeonStore.swift`：`@Published` 44 → 37，7 个零消费者全部移出 ✅ 亲自核实

- 行数：2,181 → **2,350**（+169）。
- `@Published` 数量：44 → **37**（`grep -c '@Published'` 得 38，其中 `PigeonStore.swift:1190` 是**注释文本**含 `@Published`，实际声明 37 个）。
- **旧基线 7 个零消费者属性全部已删除** ✅：`telemetry`(旧:51)、`telemetryError`(:52)、`workspaceTelemetryByKey`(:60)、`workspaceTelemetryError`(:61)、`artifactPreviews`(:67)、`engineCatalogError`(:69)、`isCreatingMission`(:72) —— 44 − 7 = 37，**恰好等于当前数量，说明无新增 `@Published`**。
- **是否出现新的零消费 `@Published`** ✅ **无**。对 37 个属性逐个在 `Sources/`（排除 `PigeonStore.swift` 自身）grep `\.属性名\b`：6 个属性外部直接引用为 0，但**全部经 `PigeonStore` 内部派生访问器被 UI 消费**：

| 属性 | 派生访问器 | 外部消费点 |
|---|---|---|
| `isArchivingMission` / `isDeletingMission` / `isRenamingMission` | `PigeonStore.swift:172` `isMutatingMission` | `MissionChatView.swift:547,557,565` |
| `loadedMessageMissionIDs` | `PigeonStore.swift:179-181` `hasLoadedMessages(for:)` | `MissionChatView.swift:88` |
| `missionTelemetryByMission` | `PigeonStore.swift:200-201` `missionTelemetry(missionID:slot:)` | `MissionTelemetryPopover.swift:37`、`MissionHeaderView.swift:151`、`MissionChatView.swift:490` |
| `workspaceSessionsByKey` | `PigeonStore.swift:218-219` `workspaceSessions(for:)` | `BindSessionSheet.swift:113`、`MissionChatView.swift:206` |

- 其余 31 个属性均有 ≥1 处外部直接引用（最少 1 处：`discoveredProjectsError`、`isBindingSession`、`isRearming`、`isStopping`、`isSyncingExternalSessions`、`lastErrorMessage`、`lastWorkspaceFileError`、`missionRolePreferences`、`quotaError`、`sessionHistoryError`、`workspaceSessionsError`、`workspaceSessionsLoadingKey`）。
- ⚠️ `messageLoadCounts` 仍是 `private` 非 `@Published`（`PigeonStore.swift:111`），`isLoadingMessages(for:)`（`:183-185`）**仅在 Store 内部**被调用（`:1046`、`:1136`），UI 零消费 —— 与旧基线一致，未修复。
- 另新增 2 个非 Store 的 `@Published`：`UI/WorkspaceBindingView.swift:286`、`UI/RoleManagementView.swift:334`（自动保存队列的 `status`，与 Store 扇出无关）。

#### 4.2 `consumeWebSocket` 心跳路径：`@Published` 写入次数 ✅ 亲自核实

`PigeonStore.swift:1182-1221`：

| 帧类型 | 条件 | `@Published` 写入 | 旧基线 |
|---|---|---:|---:|
| `.heartbeat` / `.events` | 已 online 且 `stateAdvanced == false` | **0** | 3 |
| `.heartbeat` / `.events` | 已 online 且 `stateAdvanced == true` | **2**（`state` + `lastSyncedAt`） | 3 |
| `.heartbeat` / `.events` | 非 online（证明 socket 存活） | **2**（`connectionState` + `lastSyncedAt`） | 3 |
| `.hello` | — | 0–1（`connectionState`，仅当非 online）+ 0–1（`lastErrorMessage`，仅当非 nil） | — |

机制依据：
1. `PigeonStore.swift:1192-1201`：先 `var nextState = state` → `PigeonReducer.apply(frame:to:&nextState)` → `let stateAdvanced = nextState != state` → **仅当 `stateAdvanced` 才写 `state`**（`:1199-1201`）。
2. `ConnectionCoordinator.swift:66-80` `noteOnlineActivity`：已 online 且 `!stateAdvanced` 时 `guard stateAdvanced else { return update }` 返回**空 `Update`**（`:76`）。
3. `PigeonStore.swift:741-751` `applyConnectionUpdate`：三个字段各自带 `!=` 守卫（`connectionState != next`、`lastSyncedAt != timestamp`、`lastErrorMessage != nil`），空 `Update` → **0 次写入**。
4. `ConnectionCoordinator.swift:3-11` 注释明确「An unchanged heartbeat on an already-online connection returns an empty update, which means zero `@Published` writes on the hot path」。

#### 4.3 `MessageRowView.swift`：0 处 `@ObservedObject` + 父级预建索引 ✅ 亲自核实

- `UI/MessageRowView.swift`（603 行）中 `@ObservedObject` / `@StateObject` / `@EnvironmentObject` / `store.` **全部 0 命中** ✅
- `MessageRowDisplayModel`（`MessageRowView.swift:24-51`）：**全部 22 个字段均为 `let`**，`Equatable, Identifiable`，`var id: String { message.id }` —— 不可变展示模型 ✅
- 工厂 `MessageRowDisplayModel.make(message:sessionsByID:roles:engineCatalog:isArchivedMission:canWrite:)`（`:57-64`）接收**父级预建**的 `sessionsByID: [String: SessionSnapshot]`。
- **父级预建索引**：`UI/MissionChatView.swift:94-101` `private var sessionsByID` 用 `Dictionary(... uniquingKeysWith: { _, latest in latest })` 从 `store.state.sessions` 一次构建（注释 `:91-93` 说明「indexed once for the entire timeline. Rows never filter sessions themselves」）；经 `MissionChatView.swift:166` 传入 `MissionTimelineView`（声明于 `MissionTimelineView.swift:177`），再于 `MissionTimelineView.swift:246-253` 传入 `MessageRowDisplayModel.make`。
- `MessageRow` 视图结构体：`MessageRowView.swift:183-184`（`struct MessageRow: View { let model: MessageRowDisplayModel`）。
- 全 `UI/` 目录仍有 **28 处 `@ObservedObject`**（`MissionComposerView:154`、`MissionTelemetryPopover:26`、`PigeonRootView:14,122,432`、`Components:215,242,564` 等），但**消息行已不在其中** ✅

#### 4.4 `missionTelemetryRefreshKey`：彻底不含 `highWater` ✅ 亲自核实

- `UI/MissionChatView.swift:106-111`：
  ```swift
  private var missionTelemetryRefreshKey: String {
      MissionTelemetryRefreshKey.make(missionID: missionID, sessions: store.sessions(for: missionID))
  }
  ```
- `MissionTelemetryRefreshKey.make`（`UI/MissionTimelineView.swift:92-109`）：只取 `session.missionID == missionID && session.active` 的会话，按 `id` 排序，拼接 `[session.id, String(session.rev), session.state, session.nativeRef ?? ""]`（`:99-106`），前缀 `missionID`（`:107`）。**不含 `highWater`、不含 `slot`、不含时间戳、不含 generation、不含 run id**（`:87-91` 注释逐项声明排除）。
- 挂载点：`MissionChatView.swift:392` `.task(id: missionTelemetryRefreshKey) { await store.refreshMissionTelemetry(missionID: mission.id) }`。
- `highWater` 在 `Sources/` 中的全部命中均位于 `Models/PigeonWSFrame.swift`、`Models/PigeonModels.swift`、`State/PigeonReducer.swift`、`State/PigeonStore.swift:883,889,890,922` —— **无任何 UI 视图消费** ✅

#### 4.5 `MissionTimelineView.swift`：Wave 6e 非懒加载窗口完整保留 ✅ 亲自核实

- 文件：`UI/MissionTimelineView.swift`，343 行。
- `MissionChatWindowSlice`（`:65-81`）：`defaultLimit = 25`（`:66`）、`step = 25`（`:67`）、`init(messages:limit:)` 用 `Array(messages.suffix(clampedLimit))`（`:75`）、`hiddenCount`（`:77`）、`nextExpandCount = min(Self.step, hidden)`（`:79`）—— **默认 25 条 / 步长 25，与 Wave 6e 一致** ✅
- **非懒加载 `VStack`**：`MissionTimelineView.swift:214` `VStack(alignment: .leading, spacing: 14)`（在 `ScrollViewReader` → `ScrollView` 内，`:212-213`）。
- **底部哨兵**：`static let bottomAnchorID = "mission-chat-bottom-anchor"`（`:192`），`Color.clear.frame(height: 1).id(Self.bottomAnchorID)`（`:264-266`），`proxy.scrollTo(Self.bottomAnchorID, anchor: .bottom)`（`:327`、`:335`）。
- 显式红线注释：`:170-172`「Deliberately non-lazy: a plain `VStack` over the `MissionChatWindowSlice` keeps the Wave 6e windowed rendering and scroll planner behavior exactly as before. **Never use a lazy stack here.**」
- **聊天流中无 `LazyVStack`** ✅：全 `Sources/` 的 `LazyVStack` 共 5 处，**全部不在聊天流**：`WorkspaceBindingView.swift:105`、`SessionHistorySheet.swift:193`、`WorkspaceFilePreviewSheet.swift:719`、`QuotaView.swift:32`、`RoleManagementView.swift:81`。
- 滚动计划器保留：`MissionChatScrollTrigger`（`:7-12`）、`MissionChatScrollPlan`（`:14-17`）、`MissionChatScrollPlanner.plan`（`:19-44`）、`MissionChatScrollTracker`（`:46-61`）、`MissionChatScrollTargetBox`（`:83-85`）、`scheduleScroll` 120ms 二次校准（`:316-337`）。
- `MissionChatScrollTests.swift` 存在且已扩充：91 行 / 6 个测试 → **183 行 / 10 个测试** ✅

#### 4.6 `State/MarkdownDocument.swift`：已完整脱离 `UI/` ✅ 亲自核实

- 位置：`apple/Packages/PigeonKit/Sources/PigeonKit/State/MarkdownDocument.swift`，**891 行**；`UI/MarkdownMessageView.swift` 保留 **633 行**（旧 1,469 行）。`UI/` 下已无 `MarkdownDocument.swift` ✅
- **blockquote 嵌套深度上限** ✅：
  - `maxMarkdownNestingDepth = 2`（`MarkdownDocument.swift:146`）
  - `MarkdownCodeForwarding.isRenderableMarkdown` 守卫：`guard markdownDepth < maxMarkdownNestingDepth else { return false }`（`:135`）
  - `parseUncached` 签名改为 `parseUncached(_ text: String, depth: Int = 0)`（`:267-270`）；`let canOpenQuote = depth < maxMarkdownNestingDepth`（`:279`）；引用块递归 `parseUncached(quoteLines.joined(separator: "\n"), depth: depth + 1)`（`:329-332`）—— **旧基线「引用块递归调用 `parseUncached` 不受深度上限约束」的缺陷已修复** ✅
  - 注释 `:264-266` 明确「at `maxMarkdownNestingDepth` further `>` lines stay ordinary paragraph text so hostile input cannot nest unboundedly」。
  - ⚠️ 细节：嵌套引用仍走 `parseUncached`（`:329`）**不经过 `parseCache`**；但因深度上限为 2，最坏递归层数有界。
- **块解析有界缓存** ✅：`parseCache: NSCache<NSString, MarkdownDocumentCacheEntry>`（`:257-262`），`countLimit = 128`（`:259`）、`totalCostLimit = 2 * 1024 * 1024`（2 MiB，`:260`）；`parse` 以全文为 key、cost = `text.utf8.count`（`:243-255`）。
- **`MarkdownInlineFormatter` 有界 `NSCache`（新增）** ✅：
  - `MarkdownInlineFormatter` 现位于 `MarkdownDocument.swift:838`（已从 `UI/` 迁入 `State/`）。
  - `inlineCacheCountLimit = 256`（`:839`）、`inlineCacheTotalCostLimit = 2 * 1024 * 1024`（2 MiB，`:840`）。
  - `cache: NSCache<NSString, MarkdownInlineCacheEntry>`（`:844-849`），`countLimit`/`totalCostLimit` 于 `:846-847` 应用。
  - `attributedString(from:)`（`:851-863`）以全文为 key、cost = `text.utf8.count`；缓存条目 `MarkdownInlineCacheEntry` 为 `final class` + `let attributed`（`:830-836`，注释说明「`NSCache` may return the same entry to concurrent callers, so entries are never mutated after init」）。
  - `uncachedAttributedString(from:)`（`:867-886`）保留为纯函数供缓存未命中与测试对比使用。
  - **旧基线「行内 `MarkdownInlineFormatter.attributedString` 无缓存」已修复** ✅
- 消费方：`UI/MarkdownMessageView.swift:62`、`:366` 调 `MarkdownInlineFormatter.attributedString(from:)`。

---

### 模块 5｜测试资产、守卫覆盖与 `docs/current-state.md` 一致性对账

#### 5.1 Go 测试资产 ✅ 亲自核实

**总计 375 个 `func Test`，45 个 `_test.go` 文件（32,698 行），分布在 17 个包**：

| 包 | 测试数 | 包 | 测试数 |
|---|---:|---|---:|
| `internal/core` | **88** | `internal/protocol` | 13 |
| `internal/adapter` | **69** | `internal/apns` | 12 |
| `internal/api` | 30 | `cmd/pigeond` | 11 |
| `internal/telemetry` | 28 | `internal/store` | 8 |
| `internal/archguard` | 27 | `internal/pollcache` | 8 |
| `internal/quota` | 25 | `internal/engine` | 6 |
| `internal/observer` | 24 | `internal/uds` | 5 |
| `internal/discovery` | 17 | `internal/rosqlite` | 2 |
| | | `internal/mcp` | 2 |

（合计 375 ✅）

**并发 / 短模式标记**（全 `internal/**` + `cmd/**` 的 `*_test.go`）：

| 标记 | 旧基线 | 新基线 |
|---|---:|---:|
| `t.Parallel()` | 0 | **0** |
| `testing.Short()` | 0 | **0** |
| `func TestMain` | 0 | **0** |
| `//go:build` build tag | 0 | **0** |

→ **Wave 7 未引入任何测试并发或短模式**；全量 `-race` 仍为串行执行，无短模式可跳过重型用例。

**新增测试文件（13 个）**：`core/execution_methods_test.go`(396 行/3)、`core/report_done_contract_test.go`(672/8)、`core/observer_ownership_test.go`(251/2)、`core/wave7a2_mission_rev_test.go`(451/2)、`adapter/manager_wave7_test.go`(501/7)、`adapter/dispatch_finished_test.go`(303/1)、`adapter/run_sink_wave7e_test.go`(110/2)、`protocol/contract_fixtures_test.go`(371/5)、`engine/engine_test.go`(328/6)、`pollcache/pollcache_test.go`(417/8)、`rosqlite/rosqlite_test.go`(88/2)、`cmd/pigeond/lifecycle_test.go`(422/5)、`cmd/pigeond/main_test.go`(244/6)。

**旧报告 §4.3 的「真实 `*core.Hub` 三个执行方法零测盲区」** ✅ **已修复**：`internal/core/execution_methods_test.go`（396 行 / 3 个测试）新增。旧报告指出的 `SetExecutionSessionNativeRef`/`FinishExecution`/`ReportExecutionFailed` 仅被 fakeHub 覆盖的问题已由该文件补齐（✅ 文件存在且含 3 个 `func Test`；未运行测试，故不验证断言强度）。

#### 5.2 Swift 测试资产 ✅ 亲自核实

**总计 312 个 `func test*`，21 个 `.swift` 文件（15,182 行），0 个 `@Test` 宏（纯 XCTest）**：

| 文件 | 测试数 | 文件 | 测试数 |
|---|---:|---|---:|
| `PigeonStoreTests.swift` | **40** | `HumanPresentationTests.swift` | 13 |
| `WorkspaceDispatchTests.swift` | **39** | `ProtocolContractTests.swift` | 12 |
| `MarkdownMessageTests.swift` | 35 | `ComposerIntentTests.swift` | 12 |
| `MissionRefreshCoordinatorTests.swift` | 25 | `NetworkResilienceTests.swift` | 11 |
| `PigeonReducerTests.swift` | 19 | `ConnectionCoordinatorTests.swift` | 11 |
| `TelemetryTests.swift` | 17 | `MissionChatScrollTests.swift` | 10 |
| `LocalPairingAdminTests.swift` | 17 | `EngineRegistryTests.swift` | 10 |
| `MissionChatViewTests.swift` | 16 | `ContractFixturesTests.swift` | 10 |
| `MessageRowDisplayModelTests.swift` | 13 | `TelemetryIntegrationTests.swift` | 1 |
| | | `PigeonIntegrationTests.swift` | 1 |
| | | `TestSupport.swift` / `IntegrationHarness.swift` | 0（纯 helper） |

（合计 312 ✅；全部 312 个 `func test*` 均为标准 XCTest 签名 `func testX() [async] [throws] {`，无 helper 误计）

**新增 Swift 测试文件（7 个）**：`ComposerIntentTests.swift`(681/12)、`ConnectionCoordinatorTests.swift`(387/11)、`ContractFixturesTests.swift`(685/10)、`EngineRegistryTests.swift`(623/10)、`MessageRowDisplayModelTests.swift`(693/13)、`MissionChatViewTests.swift`(509/16)、`MissionRefreshCoordinatorTests.swift`(1,074/25)。

#### 5.3 跨端共享夹具 `testdata/contracts/report_done_fixtures.json` 的精确消费测试名 ✅ 亲自核实

**夹具本体**（4,166 字节）：`schema = "pigeon.report_done.contract_fixtures.v1"`；`max_images=4`、`max_image_bytes=10485760`、`max_command_text_bytes=32768`、`max_proposal_count=3`；**`new_format` 6 例 + `legacy_format` 3 例**，ID 与 `docs/current-state.md:823-828` 完全一致；`truncated` 仅出现在 `external_sync_done_truncated`；历史用例 `body` 仅含 `kind`/`outcome`/`artifact_ids`；无真实路径/域名/凭据 ✅

**Go 侧实际读取该文件的测试（5 个）**：

| 测试名 | 文件:行（声明 / 读取） |
|---|---|
| `TestReportDoneContractFixtureConstantsAndIDs` | `internal/protocol/contract_fixtures_test.go:80` / `:81` |
| `TestReportDoneContractFixturesDecodeRoundTripAndLegacyOmission` | 同文件 `:149` / `:150` |
| `TestReportDoneStructuredFieldsDecodeThroughMCPReport` | 同文件 `:296` / `:297` |
| `TestClassifyPushOutcomeMatchesSharedContractFixtures` | `internal/core/report_done_contract_test.go:95` / `:96` |
| `TestPushMetadataUsesStructuredOutcomePrecedence` | 同文件 `:227` / `:232`（+`:247`） |

读取路径常量：`contract_fixtures_test.go:13` `reportDoneFixturePath = "../../testdata/contracts/report_done_fixtures.json"`；`report_done_contract_test.go:15` `reportDoneContractFixturePath`（同值）。

**Swift 侧实际读取该文件的测试（4 个）**：

| 测试名 | 文件:行（声明 / 读取） |
|---|---|
| `testFixtureSchemaAndBoundaryConstants` | `ContractFixturesTests.swift:227` / `:228`（`loadFixture()`） |
| `testRawFixtureRequiredKeysAndLegacyAbsence` | 同文件 `:252` / `:253`（`rawFixture()`） |
| `testNewFormatFixtureCasesDecodeAndRenderWithStructuredSemantics` | 同文件 `:298` / `:299`（`loadFixture()`） |
| `testLegacyFormatFixtureCasesDecodeNilAndFallBackToTextSemantics` | 同文件 `:321` / `:322`（`loadFixture()`） |

读取路径：`ContractFixturesTests.swift:77-81` `fixtureData()` = `locateRepositoryRoot().appendingPathComponent("testdata/contracts/report_done_fixtures.json")`；`locateRepositoryRoot()` 定义于 `IntegrationHarness.swift:60`。

> ⚠️ 细节：`ContractFixturesTests.swift` 的另外 **6 个测试**（`testStructuredOutcomeStatusWinsOverLegacyFailureText:339`、`testInterruptedStructuredStatusIsPresentedAsFailure:385`、`testOutcomeStatusNormalizationAndLegacyFallback:402`、`testStructuredOriginWinsOverLegacyExternalPrefix:454`、`testTruncatedUsesExplicitFlagWithoutLegacyHeuristics:582`、`testReportDoneHelpersGuardKindAndOtherKindsKeepLegacyPrefixSplitting:636`）**使用内联 body，不读取共享夹具**。因此双端共享夹具的实际消费面是 **Go 5 + Swift 4 = 9 个测试**，而非该文件全部 10 个 Swift 测试。

#### 5.4 `docs/current-state.md` 关键指标逐条抽核 ✅ 亲自核实

| 文档声称 | 位置 | 源码事实 | 判定 |
|---|---|---|---|
| **16 个顶层 Go 包** | `:134,137` | `ls internal/` = 16 个目录（adapter/api/apns/archguard/core/discovery/engine/mcp/observer/pollcache/protocol/quota/rosqlite/store/telemetry/uds）✅；另有子包 `internal/uds/client`（文档 `:136,158` 已声明） | **✅ 一致** |
| `internal/core`「只依赖 protocol 与 store」 | `:141` | 内部导入确实仅 protocol + store ✅；但 `core/artifact.go:16` 另导入第三方 `golang.org/x/sys/unix` | **⚠️ 措辞不精确**（内部包层面准确） |
| **SQLite `user_version = 6`** | `:12,104,163,843` | `internal/store/schema.go:6` `currentSchemaVersion = 6`；`store.go:173` `PRAGMA user_version = ` + 该值 | **✅ 一致** |
| **15 张业务表** | `:104,161,843` | `internal/store/schema.go` 恰好 15 条 `CREATE TABLE IF NOT EXISTS`（control_state / missions / ledger_entries / runs / sessions / messages / artifacts / gates / operations / events / leases / devices / pairings / role_profiles / workspace_bindings） | **✅ 一致** |
| **20 条 `/v0/*` 路由** | `:18,104,144,206,843` | `internal/api/server.go:325-344` 恰好 20 条 `mux.HandleFunc` | **✅ 一致** |
| 除 `POST /v0/pair/complete` 外全部要求 Bearer | `:18,208-209` | `:325-343` 共 19 条用 `s.authed(...)`；`:344` `POST /v0/pair/complete` 用 `s.handlePairComplete`（无 authed） | **✅ 一致** |
| **14 个命令动作** | `:19,230,255` | `internal/protocol/sync.go:261-274` 恰好 14 个 `Command*` 常量；`ValidCommandAction`（`:285-292`）遍历 `CommandActions` | **✅ 一致** |
| **4 个 Go 直接依赖** | `:131` | `go.mod:5-10` 恰好 4 条非 indirect require；archguard `TestDependencySurfaceIsMinimal`（`archguard_test.go:1294-1343`）断言同一集合 | **✅ 一致** |
| `go.mod` / `go.sum` **字节未变** | `:131` | `git rev-parse f088edd:go.mod` = `dc9ce6bd…` = `a4aed7f:go.mod`；`go.sum` 同为 `101c2e70…`；`git diff --stat f088edd a4aed7f -- go.mod go.sum` 输出为空 | **✅ 一致（已用 blob hash 证明）** |
| **0 个 Swift 第三方依赖** | `:15,332` | `apple/Packages/PigeonKit/Package.swift:15` `dependencies: []`；平台 `.macOS(.v14)` / `.iOS(.v17)`（`:9-10`） | **✅ 一致** |
| 上行恰好 4 个 MCP 工具 | `:17` | 未逐个核（本次范围外） | **⚠️ 未核** |
| `report.done` 生产者映射表（7 行） | `:791-801` | 逐行核对（见下） | **✅ 全部一致** |
| 推送类别优先级（6 步） | `:805-814` | `internal/core/hub.go:369-401` `classifyPushOutcome` 逐步一致 | **✅ 一致** |
| 共享夹具 6 新 + 3 历史用例 ID | `:823-828` | 夹具 JSON 逐个 ID 一致 | **✅ 一致** |
| 边界常量 4 项 | `:833-840` | `max_images=4`、`max_image_bytes=10485760`、`max_command_text_bytes=32768`、`max_proposal_count=3`；源码：`core/artifact.go`（`len(ids) > 4`）、`core.MaxMissionImageBytes = 10 << 20`、`core/hooks.go:29` `maxExecutionReplyBytes = 128 << 10` / `maxDispatchPromptBytes`、`adapter/proposal.go` `maxDispatchProposalsPerReply = 3` | **✅ 一致**（`max_command_text_bytes` 的 `hooks.go` 位置经 `grep` 确认存在） |
| `PigeonKit` 模块清单（`Models`/`State`/`Transport`/`Storage`/`UI`） | `:338-343` | 实际目录文件逐一比对：Models 4、State 10、Transport 3、Storage 3、UI 21 —— **与文档列举完全一致，无遗漏、无多余** | **✅ 一致** |
| `internal/rosqlite`「只暴露该方法」 | `:155` | `rosqlite.go` 仅 1 个导出符号 `OpenImmutable` | **✅ 一致** |
| `internal/engine`「stdlib-only 零依赖叶包」 | `:154` | `engine.go:11` `import "strings"` | **✅ 一致** |
| `internal/pollcache`「stdlib-only 叶包」 | `:156` | `pollcache.go:11-15` = `context`/`sync`/`time` | **✅ 一致** |

**`report.done` 生产者映射表逐行核对** ✅：

| 文档行 | `outcome_status` / `origin` / `truncated` | 源码依据 |
|---|---|---|
| `ReportExecutionDone`（本机派发成功） | `done` / `local_dispatch` / 三条件 | `core/execution_lifecycle.go:444` `"done", "local_dispatch", truncated, now`；`:420` `truncated := report.Truncated \|\| len([]byte(trimmedSummary)) > maxExecutionReplyBytes`（`hooks.go:29` = 128 KiB）；`adapter/run_sink.go:247` `Truncated: len([]byte(originalSummary)) > maxChatSummaryBytes`（`manager.go:27` = 128 KiB） |
| `ReportExecutionFailed` | `failed` / `local_dispatch` / 省略 | `core/execution_lifecycle.go:487` `"failed", "local_dispatch", false, now` |
| `PublishObservedTurnReport` | `done` / `external_sync` / `artifactEligible` | `core/observer.go:355` `OutcomeStatus: "done", Origin: "external_sync", Truncated: artifactEligible`；`:250` `artifactEligible := len([]byte(summary)) > maxObservedReplyBytes`（`observer.go:14` = 128 KiB） |
| `Hub.Recover` 启动恢复补写 | `interrupted` / `recovery` / 省略 | `core/recover.go:131` `OutcomeStatus: "interrupted", Origin: "recovery"`；`:13` 原文常量与文档一致 |
| MCP `report(kind=done)` | `done` / `mcp_report` / 省略 | `core/report.go:130` `OutcomeStatus: "done", Origin: "mcp_report"` |
| `pigeond admin report --status done` | `done` / `admin_report` / 省略 | `core/admin.go:194` `OutcomeStatus: "done", Origin: "admin_report"` |
| `pigeond admin report --status failed` | `failed` / `admin_report` / 省略 | `core/admin.go:189` `OutcomeStatus: "failed", Origin: "admin_report"` |

**archguard 守卫覆盖升级**（旧报告 P0 #6）✅：
- `isStdlib` 误判修复 + 反例自检：`TestIsStdlibClassification`（`archguard_test.go:2477-2498`），用例含 `{"pigeon/internal/engine", false}`（`:2488`）。
- 额度 HTTP 客户端移出 `internal/protocol`：新增 `internal/quota/http_client.go`；`checkProtocolIsolation`（`:213-224`）禁止 protocol 导入 `pigeon/internal/engine`。
- observer 只读守卫：`checkObserverIsolation` + `checkSQLiteDelegation("observer", …)`（`:1266-1271`）。
- INV-1 引擎中立：`checkEngineImportIsolation`（`:1184-1194`）+ `TestINV1EngineNeutralPackagesNeverImportEngine`（`:1277-1290`）+ `checkHarnessModelTokens`（`:159-170`）。
- 新增 rosqlite 唯一入口守卫（`:974-980`）与 pollcache 叶包/导入面守卫（`:996-1043`）。

---

## 三、残留技术债与文档偏差清单

### 3.1 残留技术债（代码事实）

| # | 项 | 依据 | 严重度 |
|---:|---|---|---|
| 1 | **3 个旧 Go 热点文件未拆分**：`observer/providers.go` 1,021 行（现为全仓最大 Go 文件）、`observer/history.go` 798 行、`api/server.go` 964 行 | `internal/observer/providers.go`、`internal/observer/history.go`、`internal/api/server.go`；后两者 **blob 与 `f088edd` 完全一致**（未出现在 `git diff --name-status`） | 中 |
| 2 | **`PigeonModels.swift` 未拆分**：1,815 行（旧 1,813，仅 +2） | `apple/Packages/PigeonKit/Sources/PigeonKit/Models/PigeonModels.swift` | 中 |
| 3 | **Swift 唯一残留引擎触点**：`WorkspaceBindingView` 的 agy 专属 `providerHints["agy"]` 表单 | `UI/WorkspaceBindingView.swift:213,373,801,880,882` | 低 |
| 4 | **Go 18 处公共编排仍需为新引擎修改**（含 4 处硬编码 `switch`：`catalog.go:226`、`providers.go:199`、`history.go:220/287/294`、`roles_wiring.go:80/128`） | 见模块 2.4 C 类 | 中 |
| 5 | **跨语言引擎表一致性无机械守卫**：无任何测试同时读取 `internal/engine/engine.go` 与 `State/EngineRegistry.swift`；仅靠两份手工冻结表 | `grep -rln 'EngineRegistry.swift' internal apple/.../Tests` = 0 命中；`engine_test.go:19-94`、`EngineRegistryTests.swift:84` | 中 |
| 6 | **archguard 引擎 token 正则需手动维护**：新引擎名不加入 `harnessModelTokenRE` 则 core/store 引擎中立守卫漏检 | `internal/archguard/archguard_test.go:157` | 中 |
| 7 | **Go↔Swift 引擎解析集合存在潜在语义差异**：Swift `byKey` 索引 `[id] + aliases + hintKeys`，Go 只匹配 `ID` + `Aliases`（当前数据下等价） | `EngineRegistry.swift:123-131` vs `engine.go:120-130,142-152` | 低（潜伏） |
| 8 | **P2 五项重复底座全部未动**：zstd 寻路 4 份、JSONL 扫描 9 份、截断语义 11 种、家目录展开 13 处、`NO_PROXY` 字面量 3 份 | 见模块 3.3 | 低（按路线图属 P2 按需触发） |
| 9 | **`quota`/`telemetry` 仍各存 1 份字节相同的 `providerUnconfigured` + 1 份仅类型参数不同的 `xxxEngineEntries`** | `quota/aggregator.go:88-91` vs `telemetry/aggregator.go:90-93`；`quota:77-86` vs `telemetry:79-88` | 低 |
| 10 | **测试仍零并发、零短模式**：375 个 Go 测试 0 个 `t.Parallel()` / `testing.Short()` / `TestMain` / build tag | 全 `internal/**` + `cmd/**` 的 `*_test.go` grep | 低（与旧基线一致） |
| 11 | **`messageLoadCounts` 仍非 `@Published`，`isLoadingMessages(for:)` UI 零消费** | `State/PigeonStore.swift:111,183-185`（仅 `:1046,1136` 内部调用） | 低（与旧基线一致） |
| 12 | **`store` 的 `GetWorkspace`/`ListWorkspaces` 纯别名冗余仍在** | `internal/store/queries_workspace_lease.go:1-2`（注释自认） | 低 |
| 13 | **`adapter/lease_renew.go` 职责轻微错位**：通用 `reportFailure` 放在「租约续期」文件 | `internal/adapter/lease_renew.go:46` | 低（纯组织） |
| 14 | **`MessageRowDisplayModel.make` 每行仍执行 `Array(sessionsByID.values)`**（O(S) 物化，只是省掉了 filter 谓词） | `UI/MessageRowView.swift:67` | 低 |
| 15 | **quota Provider 自身 id 与注册表规范 id 不一致**：`quota.Entry.ProviderName` 用 `spec.ID`（`dsh`/`mcode`），但 Provider 的 `Snapshot()` 返回 `Provider: "deepseek"` / `"minimax"` | `cmd/pigeond/roles_wiring.go:90` vs `internal/quota/deepseek.go:21,63`、`internal/quota/minimax.go:23,59` | 低（可能影响客户端按 `provider` 字段归一化） |

### 3.2 文档偏差（`docs/current-state.md`）

| # | 偏差 | 位置 | 说明 |
|---:|---|---|---|
| 1 | `internal/core`「只依赖 protocol 与 store」未提第三方 `golang.org/x/sys/unix` | `:141` | 内部包层面准确；`core/artifact.go:16` 另有 1 个第三方导入 |
| 2 | 共享夹具「由 … 共同读取」未区分**实际读取**与**同文件内联**的测试 | `:821-830` | 实际读取夹具的是 Go 5 个 + Swift 4 个测试；`ContractFixturesTests.swift` 另 6 个测试用内联 body |
| 3 | 未记录「16 个顶层 Go 包」之外还有第 17 个包 `internal/uds/client` 的**导入面**（仅 `protocol`） | `:136,158` | 文档已声明该子包存在，但未列其依赖；实测 `uds/client/client.go:18` 仅导入 `pigeon/internal/protocol`（符合其 `:1-2` 「imports no storage, core, or adapter package」声明） |
| 4 | 未记录 Wave 7 **未拆分**的 3 个 Go 热点文件与 `PigeonModels.swift` | `:744-782`（§17.1 7c/7d） | 文档称「同包拆分 Go 巨石（… 等）」与「`MissionChatView` 拆为 …」，未说明 `observer/providers.go`、`observer/history.go`、`api/server.go`、`PigeonModels.swift` 仍为巨石 |
| 5 | 未记录跨语言引擎表**无共享夹具**（与 `report_done_fixtures.json` 不同） | `:154`（称「Go 与 Swift `EngineRegistry` 逐字段镜像」） | 镜像成立（我已逐项核实），但无机械守卫 |

> 上述 5 项均为**表述精度**问题，未发现任何**数值性失实**。文档声称的 16 包 / `user_version=6` / 15 表 / 20 路由 / 14 动作 / 4 Go 直接依赖 / 0 Swift 第三方依赖 / `go.mod`+`go.sum` 字节未变 / 7 行生产者映射 / 6 步推送优先级 / 4 项边界常量 / 5 个 `PigeonKit` 模块文件清单 —— **全部与源码一致** ✅

---

## 四、核实边界声明

### ✅ 亲自核实（本轮由我直接执行工具命令并读取结果）

- **基线**：`git rev-parse HEAD` = `a4aed7f…`；`git describe --exact-match` = `v0.7-wave7`；`git branch --contains HEAD` = `develop` + `main`。
- **规模**：新基线全部 4 类（Go 生产 / Go 测试 / Swift 生产 / Swift 测试）的文件数与行数；旧基线同口径经 `git ls-tree -r f088edd` + `git cat-file blob` 逐文件 `wc -l` 复算，并定位出旧文档 32,950 的口径规则（排除 2 个 Swift helper）。
- **包依赖**：17 个包的生产文件 `import` 块全量解析（含 `internal/uds/client` 子包）；`core`/`store`/`protocol`/`engine`/`rosqlite`/`pollcache` 六个包的完整 import 块逐文件读取；DAG 无环性经拓扑序验证。
- **巨石拆分**：8 个 Go 热点 + 3 个 Swift 热点的旧行数（git blob）与新行数（工作树）；`gates.go`/`discovery.go` 的 `D`（删除）状态；6 个 core 拆分文件的头部契约注释与 B1–B11 映射；`cmdMu` 全部出现点；8 个 `*Tx` 的定义与调用点；14 个 `command*` 方法的跨文件调用点扫描；Hub 导出方法的新旧 diff（仅 `RenewLease`/`RenewWorkspaceLease`）；7 个包的重复顶层声明扫描（全部为空）；adapter 5 文件的符号归属。
- **引擎触点**：9 个别名 token 在 Go 与 Swift 生产代码的逐行扫描；旧 20 处 Go + 9 处 Swift 触点的逐项新旧对照；`internal/core` + `internal/store` 的引擎 token 零命中（大小写不敏感正则）；`core/roles.go:21` 与 `store/schema.go:230` 的无白名单确认；32 处触点的完整分类计数。
- **引擎表 1:1**：`internal/engine/engine.go` 全文（189 行）与 `State/EngineRegistry.swift` 全文（182 行）逐字段、逐引擎、逐值比对（4 × 16 = 64 项）；两侧归一化/查找语义比对；`byKey` 与 Go 匹配集合的等价性验证；跨语言守卫缺失（`grep -rln 'EngineRegistry.swift'` 零命中）。
- **底座收敛**：生产 `sql.Open`/`sql.OpenDB` 全仓扫描；`mode=ro&immutable=1` 字面量唯一性；rosqlite 导出面与 9 个调用点；`pollcache.go`（366 行）+ 两个 aggregator（204/207 行）全文读取；旧 aggregator 行数；行级重复度（96/142/146）；P2 五项（zstd 4、JSONL 9、截断 11、家目录 13、NO_PROXY 3）的逐项计数与新旧对比。
- **Apple 端**：`PigeonStore.swift` 2,350 行与 37 个 `@Published` 的行号清单；37 个属性逐个外部引用计数 + 6 个「0 外部引用」属性的派生访问器链路；`consumeWebSocket`（`:1182-1221`）+ `applyConnectionUpdate`（`:741-751`）+ `ConnectionCoordinator.swift` 全文（116 行）的心跳写入路径推导；`MessageRowView.swift` 的 `@ObservedObject`/`store.` 零命中；`MessageRowDisplayModel` 22 个 `let` 字段；`sessionsByID` 的父级构建（`MissionChatView.swift:94-101`）与传递链；`missionTelemetryRefreshKey` + `MissionTelemetryRefreshKey.make` 全文；`MissionTimelineView.swift` 全文（343 行）的 `VStack`/`MissionChatWindowSlice`/`bottomAnchorID`/滚动计划器；全 `Sources/` 的 `LazyVStack` 5 处定位；`MarkdownDocument.swift` 的 `maxMarkdownNestingDepth=2`、深度守卫 3 处、`parseCache`(128/2 MiB)、`MarkdownInlineFormatter` 缓存(256/2 MiB) 全部参数。
- **测试与文档**：375 个 Go `func Test`（17 包分布）+ 312 个 Swift `func test*`（21 文件分布）；`t.Parallel`/`testing.Short`/`TestMain`/`//go:build` 全部 0；夹具 JSON 全文（4,166 字节）逐用例核对；**9 个实际读取夹具的测试名**（Go 5 + Swift 4）经调用点→外层函数映射确认；`current-state.md` 的 16 包 / `user_version=6` / 15 表 / 20 路由 / 14 动作 / 4 依赖 / 0 Swift 依赖 / `go.mod`+`go.sum` blob hash / 7 行生产者映射 / 6 步推送优先级 / 4 项边界常量 / 5 个模块文件清单逐条核对。

### 🔎 抽查核实

本轮**未使用任何子任务/子代理**。所有数据均由我在本会话内直接执行命令获得。标注 🔎 的仅以下间接依据：
- 旧基线（`f088edd`）的**文件内容**通过 `git cat-file blob f088edd:<path>` 读取而非工作树 —— 属对象库读取，非抽查，但**未**与旧工作树做逐字节 diff（仅比对了行数与 blob hash）。
- 旧报告（`01-mapper-report.md`、`00-summary-and-roadmap.md`）中的 42 处触点、8 个热点文件、44 个 `@Published`、7 个零消费者属性等**旧基线数值**直接采信文档陈述；其中 8 个 Go 热点 + 3 个 Swift 热点的**旧行数**与 `PigeonStore.swift`/`MissionChatView.swift`/`PigeonModels.swift`/`MarkdownMessageView.swift` 的旧行数我已用 git blob 独立复核 ✅；**42 处触点的旧计数未独立复核**（我按同一分类框架重新计数得 32 处）。

### ⚠️ 待真机 / 运行时实测（本轮严格只读，未执行任何构建或测试）

1. **未运行 `go build` / `go test` / `swift test`** —— 因此「7 个包无重复顶层声明」是静态扫描结论，不等同于编译通过；拆分后的**编译正确性**、**SQL 字面量字节一致性**（`queries_*.go` 注释自称 byte-identical to baseline `c0fa749`）**未验证**。
2. **SwiftUI 实际重绘范围与频率** —— 心跳路径「0 次 `@Published` 写入」是源码路径推导；SwiftUI 对 `objectWillChange` 的实际 body 重算范围（含 `TabView` 隐藏页是否保持挂载）、`MessageRow` 改用不可变模型后的实际滚动帧率，需 Instruments / 真机实测。
3. **`MarkdownInlineFormatter` NSCache 实际命中率** —— 取决于 SwiftUI 是否重建 View 值；`countLimit=256` / `totalCostLimit=2 MiB` 的参数合理性未实测。
4. **`missionTelemetryRefreshKey` 变更后的实际遥测请求次数** —— 静态确认已不含 `highWater`，但请求频次下降幅度未实测。
5. **新增测试的断言强度** —— `core/execution_methods_test.go`（3 测试）、`engine_test.go`（6 测试）、`EngineRegistryTests.swift`（10 测试）、`ContractFixturesTests.swift`（10 测试）、`pollcache_test.go`（8 测试）、`rosqlite_test.go`（2 测试）均已确认存在且含 `func Test`/`func test`，但**未运行**，故不验证其是否真能捕获旧基线的并发漏洞、跨端漂移或契约回归。
6. **wall-clock 断言的抖动风险** —— `quota_test.go`、`api/e2e_test.go`、`NetworkResilienceTests` 的时间敏感断言未评估。
7. **新增第 5 个引擎后现有「恰好 4 项」类测试断言是否失败** —— 未验证（`engine_test.go:19-94` 与 `EngineRegistryTests.swift:84` 的冻结表需同步更新，否则必失败；`catalog.go` 的 `engine.All()` 遍历长度、`roles_wiring.go` 的 switch default 行为等未推演）。
8. **`internal/api` 零 `engine` 导入的完整性** —— 已确认 `internal/api` 生产文件无 `engine.` 引用；但 `missionSessionRef`（`server.go:490-505`）对新引擎原生 ref 形式的截断兼容性属**运行时数据形态**问题，静态不可判定。

---

**本轮产出**：无文件产物（严格只读，未创建/修改/删除任何文件）。完整复测结果即本回复正文。