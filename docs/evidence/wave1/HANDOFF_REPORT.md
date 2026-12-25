# Pigeon Phase 1a · Wave 1 — HANDOFF REPORT

> **结论：本地工程交付 COMPLETED；已按用户后续确认推送至 GitHub；微信完成通知 BLOCKED（DSH CUA 原生助手不可用）。**
> 日期：2026-12-25（Asia/Shanghai）
> 工作目录：`~/Workspaces/Pigeon`

## 1. 交付标识

| 项目 | 值 |
|---|---|
| **Wave 1 代码 + 验收目标 commit SHA** | `2cf315a3dc32fe3565dc1b497bce3ccce128f329`（短：`2cf315a`） |
| 基线文档 commit SHA | `fc9e251205ee15b35e29c0a55a5028ac0965a4e8`（短：`fc9e251`） |
| 本回执 | `docs/evidence/wave1/HANDOFF_REPORT.md`；由代码 commit 的直接 docs-only 后续提交（最终 HEAD）收录 |
| Go module | `pigeon` |
| Go 工具链 | `go1.27.5 darwin/arm64` |
| 本机内嵌 SQLite | **3.54.1**（`modernc.org/sqlite v1.64.0`） |

本次交付在独立 Git 仓库中形成 3 个脱敏后的干净提交：`fc9e251`（仅导入脱敏后的架构基线文档）→
`2cf315a`（41 个 Wave 1 代码与测试文件；验收目标）→ 仅收录本回执的 docs-only 后续提交。
验收交付阶段没有执行 `git push`，没有使用 `git add -A` / `git add .`；暂存时使用显式路径清单。
随后用户给出 `https://github.com/CRASI-AI/pigeon` 并确认推送，见 §10。

## 2. 验收命令与完整原始输出

以下五条验收命令均**原样**在 `~/Workspaces/Pigeon` 下执行，五条退出码均为 `0`。
输出为 stdout+stderr 合并后的原始结果，未删节。执行验收 3 前额外运行了一次
`go clean -testcache`（用于避免测试缓存；不计入验收命令，不改变源码）。
验收 4 的 `/tmp/pigeond-wave1` 由该命令链自行删除，仓库内无构建产物。

### 2.1 `go version`（exit 0）

```text
go version go1.27.5 darwin/arm64
```

### 2.2 `go vet ./...`（exit 0）

原始输出为空（stdout / stderr 均 0 字节）：

```text

```

### 2.3 `go test -race -v ./...`（exit 0）

共 **42** 个 `=== RUN` / **42** 个 `--- PASS` / **0** 个 FAIL；8 个包报告中有 6 个 `ok`，`cmd/pigeond` 与 `internal/uds/client` 无测试文件。完整原始输出：

```text
?   	pigeon/cmd/pigeond	[no test files]
=== RUN   TestCoreHasNoHarnessModelCoupling
--- PASS: TestCoreHasNoHarnessModelCoupling (0.30s)
=== RUN   TestDependencySurfaceIsMinimal
--- PASS: TestDependencySurfaceIsMinimal (0.00s)
=== RUN   TestMCPIsStatelessAndDoesNotWriteLogsToStdout
--- PASS: TestMCPIsStatelessAndDoesNotWriteLogsToStdout (0.06s)
=== RUN   TestWave1HasNoTCPOrWebSocketSurface
--- PASS: TestWave1HasNoTCPOrWebSocketSurface (0.05s)
=== RUN   TestSecurityMechanismsArePresent
--- PASS: TestSecurityMechanismsArePresent (0.00s)
PASS
ok  	pigeon/internal/archguard	1.682s
=== RUN   TestAskHumanBlocksOutsideTxAndDecisionWakes
--- PASS: TestAskHumanBlocksOutsideTxAndDecisionWakes (0.09s)
=== RUN   TestAskHumanTimeoutIsPendingAndGateWaitWakes
--- PASS: TestAskHumanTimeoutIsPendingAndGateWaitWakes (0.12s)
=== RUN   TestCancelledWaitsReturnPendingNeverApproval
--- PASS: TestCancelledWaitsReturnPendingNeverApproval (0.09s)
=== RUN   TestRejectedGateCannotBeReopenedAutomatically
--- PASS: TestRejectedGateCannotBeReopenedAutomatically (0.06s)
=== RUN   TestReportDoneDoesNotClosePendingHumanGate
--- PASS: TestReportDoneDoesNotClosePendingHumanGate (0.04s)
=== RUN   TestConcurrentDecideOnlyFirstExpectedRevWinsAndConsumeOnce
--- PASS: TestConcurrentDecideOnlyFirstExpectedRevWinsAndConsumeOnce (0.08s)
=== RUN   TestDecideMsgIDReplaysOriginalDecisionAndRejectsDigestChange
--- PASS: TestDecideMsgIDReplaysOriginalDecisionAndRejectsDigestChange (0.05s)
=== RUN   TestReportIdempotencyConflictAndStrictJSON
--- PASS: TestReportIdempotencyConflictAndStrictJSON (0.06s)
=== RUN   TestArtifactSecureCopyAndRejections
--- PASS: TestArtifactSecureCopyAndRejections (0.08s)
=== RUN   TestSessionSingleTurnLockAndTurnBudget
--- PASS: TestSessionSingleTurnLockAndTurnBudget (0.06s)
=== RUN   TestLimitsCanOnlyTighten
--- PASS: TestLimitsCanOnlyTighten (0.04s)
=== RUN   TestLedgerAppendAndSupersede
--- PASS: TestLedgerAppendAndSupersede (0.03s)
=== RUN   TestOperationsAreShortAndNeverLeakArtifactPath
--- PASS: TestOperationsAreShortAndNeverLeakArtifactPath (0.05s)
=== RUN   TestCausedByCannotCrossSessionsOrUseAdminDecisionAsParent
--- PASS: TestCausedByCannotCrossSessionsOrUseAdminDecisionAsParent (0.07s)
=== RUN   TestHandoffFoldbackStopsFirstThenCanContinueOnlyWithEvidence
--- PASS: TestHandoffFoldbackStopsFirstThenCanContinueOnlyWithEvidence (0.26s)
=== RUN   TestHandoffDefaultDepthBudgetIsFour
--- PASS: TestHandoffDefaultDepthBudgetIsFour (0.17s)
=== RUN   TestHandoffDefaultCountBudgetIsEight
--- PASS: TestHandoffDefaultCountBudgetIsEight (0.32s)
=== RUN   TestHandoffHeldByPendingGateDoesNotConsumeBudget
--- PASS: TestHandoffHeldByPendingGateDoesNotConsumeBudget (0.07s)
=== RUN   TestLeaseFenceMonotonicOwnershipExpiryAndRelease
--- PASS: TestLeaseFenceMonotonicOwnershipExpiryAndRelease (0.11s)
=== RUN   TestKillSwitchPersistsInvalidatesAndRearm
--- PASS: TestKillSwitchPersistsInvalidatesAndRearm (0.15s)
=== RUN   TestRecoverExpiresGatesLeasesAndCleansTempObjects
--- PASS: TestRecoverExpiresGatesLeasesAndCleansTempObjects (0.13s)
PASS
ok  	pigeon/internal/core	3.394s
=== RUN   TestPigeondServeAndMCPRealStdioJSONRPC
--- PASS: TestPigeondServeAndMCPRealStdioJSONRPC (1.15s)
=== RUN   TestUncleanServeExitFreezesNextStartup
--- PASS: TestUncleanServeExitFreezesNextStartup (0.79s)
PASS
ok  	pigeon/internal/mcp	3.649s
=== RUN   TestCanonicalJSONRFC8785Subset
--- PASS: TestCanonicalJSONRFC8785Subset (0.00s)
=== RUN   TestCanonicalJSONRejectsDuplicateAtAnyDepth
--- PASS: TestCanonicalJSONRejectsDuplicateAtAnyDepth (0.00s)
=== RUN   TestJSONCanonicalizationIsInvariantAndStable
--- PASS: TestJSONCanonicalizationIsInvariantAndStable (0.00s)
=== RUN   TestDecodeRequestStrictBodyValidation
--- PASS: TestDecodeRequestStrictBodyValidation (0.00s)
=== RUN   TestReceiptJSONRoundTrip
--- PASS: TestReceiptJSONRoundTrip (0.00s)
=== RUN   TestDecodeAllAskHumanKindsAndReportKinds
--- PASS: TestDecodeAllAskHumanKindsAndReportKinds (0.00s)
=== RUN   TestCommonCardShapeIsStable
--- PASS: TestCommonCardShapeIsStable (0.00s)
PASS
ok  	pigeon/internal/protocol	1.227s
=== RUN   TestOpenRequiresWALForeignKeysFullAndBoundedBusy
--- PASS: TestOpenRequiresWALForeignKeysFullAndBoundedBusy (0.03s)
=== RUN   TestEmbeddedSQLiteVersionAndSchemaTables
    store_test.go:70: embedded SQLite version: 3.54.1
--- PASS: TestEmbeddedSQLiteVersionAndSchemaTables (0.03s)
=== RUN   TestSchemaMigrationIsIdempotentAcrossReopen
--- PASS: TestSchemaMigrationIsIdempotentAcrossReopen (0.04s)
=== RUN   TestPartialUniqueIndexesAndForeignKeys
--- PASS: TestPartialUniqueIndexesAndForeignKeys (0.03s)
PASS
ok  	pigeon/internal/store	1.400s
=== RUN   TestPrivateSocketPermissionsHealthAndSingleInstanceLock
--- PASS: TestPrivateSocketPermissionsHealthAndSingleInstanceLock (0.04s)
=== RUN   TestUDSAdminAndRPCBusinessFlow
--- PASS: TestUDSAdminAndRPCBusinessFlow (0.07s)
=== RUN   TestRunningMarkerDetectsUncleanExitAndSupportsCleanRemoval
--- PASS: TestRunningMarkerDetectsUncleanExitAndSupportsCleanRemoval (0.01s)
PASS
ok  	pigeon/internal/uds	1.823s
?   	pigeon/internal/uds/client	[no test files]
```

### 2.4 `go build -o /tmp/pigeond-wave1 ./cmd/pigeond && /tmp/pigeond-wave1 --help && rm -f /tmp/pigeond-wave1`（exit 0）

```text
pigeond — Pigeon Phase 1a Wave 1 local Hub

Usage:
  pigeond serve --data-dir <dir>
      Start the single-instance Hub (SQLite WAL + private UDS at <dir>/pigeond.sock).
  pigeond mcp --socket <path>
      Start the stateless stdio MCP server. Capability token is read from PIGEON_TOKEN.
  pigeond admin <command> --socket <path> [flags]
      Commands: create-mission, create-run, attach-observe, decide, stop, rearm.
      Run "pigeond admin help" for flags.

Commands:
  serve   Start pigeond, its SQLite kernel, recovery scan and 0700/0600 UDS service.
  mcp     Expose exactly report, ask_human, gate_wait, handoff over stdio JSON-RPC.
  admin   Local-only Wave 1 smoke operations over the private UDS.
  help    Show this message.

Environment:
  PIGEON_TOKEN   Capability token read by "pigeond mcp" (never logged or persisted).
  NO_PROXY is pinned per-process to localhost,127.0.0.1,::1,*.local; all local
  traffic uses the Unix socket and never an HTTP proxy.
```

### 2.5 `git status --short && git log -2 --oneline`（exit 0）

`git status --short` 无输出（工作区干净）；其后两行为：

```text
2cf315a feat(wave1): implement pigeond kernel, UDS MCP, and guards
fc9e251 docs: import sanitized Pigeon architecture baseline
```

## 3. 实现摘要与护栏证据

### 3.1 交付内容

- `cmd/pigeond/main.go`：单二进制子命令 `serve`、`mcp`、`admin`。`serve` 先取单实例
  `flock` 再打开 SQLite，执行启动恢复扫描并绑定 `<data-dir>/pigeond.sock`；`mcp` 从
  `PIGEON_TOKEN` 读取能力令牌；`admin` 仅有 Wave 1 冒烟所需的 `create-mission`、
  `create-run`、`attach-observe`、`decide`、`stop`、`rearm`（及 help）。
- `internal/protocol`：冻结的业务信封、错误码、Receipt、四种工具 body、通用卡片
  `Card/CardField/CardAction`；严格 JSON（任意深度重复键拒绝、未知字段拒绝）、
  RFC 8785 JCS 子集规范化、SHA-256 请求摘要。
- `internal/store`：`modernc.org/sqlite` 纯 Go 驱动（无 CGo）；DSN 逐连接启用
  `journal_mode=WAL`、`foreign_keys=ON`、`synchronous=FULL`、`busy_timeout=5000`；
  12 张要求表（`missions`、`ledger_entries`、`runs`、`sessions`、`messages`、`artifacts`、
  `gates`、`operations`、`events`、`control_state`、`leases`、`devices`）及唯一/部分唯一索引；
  `PRAGMA user_version` Schema 迁移、短事务 `Read`/`Write`、过期 Gate/Lease 的崩溃恢复扫描。
- `internal/core`：Mission/Ledger、`report` 四型（progress/artifact/ready/done）、
  `ask_human` 四型（question/plan/scope_change/risk）、`gate_wait`、`handoff`、
  `decide`（可选 `msg_id` 幂等）、`attach-observe`、`stop`、`rearm`、单次 `ConsumeGate`。
  幂等键 `(principal_id,msg_id)` 覆盖原语、版本、完整规范化参数；同键同摘要回放原回执，
  异摘要 `ID_CONFLICT`；`decide` 并发仅首个合法 `expected_rev` 生效，其余 `STALE_REV`。
  根预算默认并持久：深度 4、交接 8、回合 24（只能收紧）；同产物集合 A→B→A 且无新证据
  首次即拒绝并暂停 run；Session `active_turn_id` 单回合串行锁；Workspace `leases.fence`
  单调递增并校验 owner/turn/epoch/expiry；Kill Switch 原子推进 epoch、持久
  `stopped=true`、使旧令牌/未消费 Gate/排队交接/租约立即失效，重启后保持，只有带当前
  epoch 的 `rearm` 恢复；异常退出由 startup marker 触发下一次启动持久冻结并推进 epoch。
- Artifact：`staged_path` 逐路径分量 `openat(O_NOFOLLOW)`，拒绝越界、符号链接与非普通
  文件；同一打开句柄上 `io.LimitReader` + SHA-256 复制，原子改名到 Hub 私有对象区，
  0400 只读；超限/摘要不符/大小不符即拒绝。该路径不进入 SQLite 事务；`ask_human` 和
  `gate_wait` 的最多 20 秒等待也在事务外。
- `internal/uds`：数据目录 0700、Socket 0600、单实例锁；仅 Unix socket 监听，无 TCP；
  并发唤醒用可复用广播 notifier（无丢失唤醒）；UDS client 的 HTTP `Transport.Proxy`
  显式为 `nil`；进程内固定 `NO_PROXY=localhost,127.0.0.1,::1,*.local`。
- `internal/mcp`：基于官方 `github.com/modelcontextprotocol/go-sdk v1.9.1` 的低层
  `Server.AddTool`，仅经 `protocol.ToolNames` 注册 **report / ask_human / gate_wait /
  handoff** 四个工具；把原始 `arguments` 字节经 UDS 转发到 Hub；`structuredContent` 与
  文本块为同一 JSON；业务错误置 `isError`，pending 不置错；不打开 SQLite、不启动 Hub，
  只写协议数据到 stdout、日志只写 stderr。
- `internal/archguard/archguard_test.go`：机械解析 AST/`go.mod`；验证 core 无具名
  Harness/模型耦合、允许导入集、MCP 严格无状态导入白名单与 `go list -deps` 传递依赖、
  无 HTTP/WebSocket 监听、依赖面仅 3 个直接模块、安全机制存在性。
- 事务边界、幂等、门禁、预算、租约、Kill Switch、恢复和真实 stdio E2E 均有测试；
  42 个 race 测试全部通过（见 §2.3）。

### 3.2 关键测试覆盖

- 幂等同摘要回放原 Receipt、同 msg_id 异摘要 `ID_CONFLICT`、任意深度重复 JSON 键拒绝、
  `caused_by` 跨 Session 或 admin 决策操作拒绝。
- Artifact 越界路径/绝对外部路径/最终及中间符号链接/超限/摘要不符/大小不符拒绝；
  同一内容摘要只读对象快照、源文件被改写后快照不变、回放不再读源文件。
- `ask_human`/`gate_wait` 有限阻塞均在事务外；等待被取消时返回 `pending` 而非批准；
  超时 `pending`、`isError=false`（MCP 映射由 `IsErrorStatus` 决定）；`report.done` 不关闭
  pending Gate。
- 并发双端 `decide`（同 `expected_rev`）恰好 1 成功、其余 `STALE_REV`；subject/selected
  option 校验；`ConsumeGate` 第二次 `GATE_ALREADY_CONSUMED`；拒绝的原提案不可自动重开。
- 默认深度 4 / 交接 8 / 回合 24（及只可收紧）；A→B→A 折返拒绝并置 `needs_human`；
  append `evidence` 账本后可继续；超限/held 不吞预算。
- 租约 fence 单调（含 release/expiry/Kill/rearm 后）、owner 冲突、TTL 过期。
- Kill Switch 持久化、重复 Stop 幂等、旧 token `STOPPED`/rearm 后 `STALE_EPOCH`、旧 Gate/
  Lease/queued 命令失效、重启仍 stopped、重启后令牌不复活（内存哈希未入库）。
- 真正构建的 `pigeond serve` + 通过官方 SDK `CommandTransport` 启动的 `pigeond mcp`
  真实 stdio JSON-RPC 闭环：list 4 tools → report progress → artifact → ask_human 阻塞 →
  另一侧 `admin decide` 批准 → MCP 立刻收到结构化批准 → gate_wait → handoff → stop/rearm。
- 异常退出（SIGKILL）→ startup marker 仍在 → 下次启动先持久 Stop；只有当前 epoch 的
  rearm 才恢复。正常 SIGINT 清理 marker，不误冻结。

## 4. 精确文件清单

Wave 1 代码提交 `2cf315a3dc32fe3565dc1b497bce3ccce128f329`（**41 files changed,
9878 insertions(+)**）的文件清单如下；未包含临时构建二进制（本回执由直接后继 docs-only 提交收录）：

```text
.gitignore
cmd/pigeond/main.go
go.mod
go.sum
internal/archguard/archguard_test.go
internal/core/admin.go
internal/core/artifact.go
internal/core/ask.go
internal/core/ask_gate_test.go
internal/core/control.go
internal/core/core_test.go
internal/core/gate.go
internal/core/handoff.go
internal/core/handoff_test.go
internal/core/helpers_test.go
internal/core/hub.go
internal/core/lease.go
internal/core/lease_control_test.go
internal/core/ledger.go
internal/core/limits.go
internal/core/recover.go
internal/core/report.go
internal/core/tokens.go
internal/core/wait.go
internal/mcp/e2e_test.go
internal/mcp/server.go
internal/protocol/card.go
internal/protocol/json.go
internal/protocol/parse.go
internal/protocol/protocol_test.go
internal/protocol/types.go
internal/store/queries.go
internal/store/schema.go
internal/store/store.go
internal/store/store_test.go
internal/store/types.go
internal/uds/client/client.go
internal/uds/lock.go
internal/uds/marker.go
internal/uds/server.go
internal/uds/uds_test.go
```

基线文档在 `fc9e251205ee15b35e29c0a55a5028ac0965a4e8` 中已完成脱敏导入：

```text
docs/architecture-baseline-v1.md
docs/phase0/01-local-recon-m4.md
docs/phase0/02-arch-protocol-astra.md
```

除此之外没有新增或修改任何受保护路径（未触碰 `docs/phase0/` 内容、`docs/architecture-baseline-v1.md`
内容，也未触碰其他工作区 / Harness / magpie / Xcode / Tailscale 配置）。

## 5. 依赖与运行时记录

| 直接依赖 | 版本 | 用途 |
|---|---|---|
| `modernc.org/sqlite` | `v1.64.0` | 纯 Go SQLite，内嵌 **SQLite 3.54.1** |
| `github.com/modelcontextprotocol/go-sdk` | `v1.9.1` | 官方 MCP Go SDK stdio Server |
| `golang.org/x/sys` | `v0.49.0` | Darwin `O_NOFOLLOW`/`openat`/`fstat` 等文件安全原语 |

- `go.mod` 直接依赖集由 archguard 机械限制为恰好上述 3 个；没有引入 `mattn/go-sqlite3`、
  WebSocket、Redis/Kafka 或 Quota/Harness 模块。
- `go version`：`go version go1.27.5 darwin/arm64`；`GOOS=darwin GOARCH=arm64`。
- 内嵌 SQLite 版本：**3.54.1**（由 `SELECT sqlite_version()` 读出，并在 `-race -v`
  输出的 `store_test.go:70` 中可见）。
- `go mod verify`（exit 0）：`all modules verified`。
- 额外验证（非验收命令）：`CGO_ENABLED=0 go build -o /tmp/pigeond-wave1-nocgo ./cmd/pigeond`
  exit 0（证明不依赖 CGo），随后删除产物。
- 运行时 PRAGMA 实测（store 测试）：`journal_mode=wal`、`foreign_keys=1`、`synchronous=2`
  （FULL）、`busy_timeout=5000`。
- 完整 `go list -m all` 依赖版本记录（含传递依赖）：

```text
pigeon
cloud.google.com/go/compute/metadata v0.3.0
github.com/dustin/go-humanize v1.1.0
github.com/golang-jwt/jwt/v5 v5.3.1
github.com/google/go-cmp v0.7.0
github.com/google/jsonschema-go v0.4.3
github.com/google/pprof v0.0.0-20261016150608-1facf8f91b50
github.com/google/uuid v1.6.0
github.com/hashicorp/golang-lru/v2 v2.0.7
github.com/mattn/go-isatty v0.0.24
github.com/modelcontextprotocol/go-sdk v1.9.1
github.com/ncruces/go-strftime v1.1.0
github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec
github.com/segmentio/asm v1.1.3
github.com/segmentio/encoding v0.5.4
github.com/yosida95/uritemplate/v3 v3.0.2
golang.org/x/mod v0.42.0
golang.org/x/oauth2 v0.35.0
golang.org/x/sync v0.24.0
golang.org/x/sys v0.49.0
golang.org/x/time v0.15.0
golang.org/x/tools v0.52.0
modernc.org/cc/v4 v4.30.6-0.20261101114202-1b9d1a076f6b
modernc.org/ccgo/v4 v4.38.1
modernc.org/fileutil v1.4.0
modernc.org/gc/v2 v2.6.5
modernc.org/gc/v3 v3.2.0
modernc.org/goabi0 v0.2.0
modernc.org/libc v1.80.1
modernc.org/mathutil v1.7.1
modernc.org/memory v1.12.1
modernc.org/opt v0.2.0
modernc.org/sortutil v1.2.1
modernc.org/sqlite v1.64.0
modernc.org/strutil v1.2.1
modernc.org/token v1.1.0
```

## 6. 使用与验证提示

- 数据目录内固定位置：`<data-dir>/pigeond.sock`、`<data-dir>/pigeond.db`；目录 0700、
  socket 0600；同数据目录第二个 `serve` 会因单实例 `flock` 失败而退出。
- 本地冒烟顺序：`admin create-mission` → `admin create-run` → `admin attach-observe`
  （stdout 的 `result.token` 仅展示一次；把它放入 `PIGEON_TOKEN` 启动 `pigeond mcp --socket`）。
- `admin decide` 需要 `--gate-id`、`--expected-rev`、`--subject`、`--decision approve|reject`；
  可选 `--msg-id` 提供幂等重放，`--reply-text`/`--selected-option` 会进入结构化回执。
- `admin stop --socket` 返回当前 epoch；`admin rearm --socket --epoch <当前 epoch>` 才会恢复。
- 所有工具均通过 `PIGEON_TOKEN` 能力令牌鉴权；令牌只在内存计 SHA-256 哈希，不落库、
  不入日志、不在 MCP 回执中回显。

## 7. 未执行项、范围外与剩余风险

1. **五项要求的验收命令全部执行且通过（exit 0）**；验收交付阶段按原指令未执行 `git push`
   （后续用户确认的 GitHub 推送见 §10）。没有验收
   命令被跳过或失败。Wave 1 明确的 Non-Goals 未实现：HTTP/WS 双端 API、SwiftUI 客户端、
   设备配对/撤销、Harness 下行 Adapter、QuotaProvider、Telemetry、原生 App 通知均留待
   Wave 2/3/4；本轮没有对这些项作任何通过声明。
2. `runs.active_ms` 与 `max_active_ms` 字段已持久化并随 limits 返回，但 Wave 1 尚未做
   “有效活跃时长”的计量/硬拒绝（无 telemetry / turn 生命周期闭环）；目前强制的是任务
   清单列出的深度 4、交接 8、回合 24 与 A→B→A 折返，不应把 active_ms 当作已经生效的
   运行时长门禁。
3. Handoff 的“模板规则”在 Wave 1 实现为固定硬校验（字段白名单、artifact 同 Mission
   校验、pending Gate 前置门、根预算、折返保护）；未引入可执行模板 DSL/独立模板解释器，
   `template_ref` 作为不可变元数据保存。
4. Gate 单次消费 `ConsumeGate` 是导出的内核领域方法并已有测试；Wave 1 没有下行调度器，
   因此没有把消费与某个外部指令入队链路相连；相关 HTTP/设备命令入口留待 Wave 2。
5. 本地 `admin` 接口没有独立设备 Bearer/配对认证；其边界是 0700 目录 + 0600 UDS +
   单实例锁。未实现 SO_PEERCRED / 同 UID 恶意进程隔离或签名分发；这属于本机单用户
   Wave 1 的剩余信任假设。`mcp` 入口只读 `PIGEON_TOKEN` 环境和内存令牌。
6. `active` 之外的长期运行资源、性能基准、真实 Harness 接入与跨进程压力/签名公证测试
   未做；本回执不声称这些能力或性能数字。
7. 本回执由代码提交 `2cf315a` 之后的直接后继 docs-only 提交收录，不改变任何代码或测试。由于 Git 提交哈希对文件内容自指不可解，本文件中的 commit SHA 记录验收目标提交 `2cf315a`；最终 HEAD 的 docs-only 提交哈希请以 `git log -2 --oneline` 为准。

## 8. 范围守门与本地提交

- 允许目录/允许文件类型清单之外的路径未新增、未修改；无临时构建产物被 git 跟踪。
- 精确暂存：先只 `git add` 脱敏后的基线三份架构文档并提交 `fc9e251`；再按 §4 的 41 个明确路径 `git add` 并提交 `2cf315a`；最后只 `git add docs/evidence/wave1/HANDOFF_REPORT.md` 提交本回执。验收交付阶段未使用 `git add -A` / `git add .` / `git push`。
- `git status --short` 在验收 5 时为空；提交本回执后工作区同样保持干净。

## 9. 完成通知

用户要求在任务完成后通过微信向指定接收账号（<已脱敏>）发送消息。本轮在交付收尾时多次调用 DeepSeek
Harness 的 Computer Use 能力（`cua.getCapabilities()` 与 `cua.getApp('/Applications/WeChat.app')`），
均返回原生错误：

```text
ToolCallError: NATIVE_IO: Writing a helper request failed
```

本机 `WeChat.app` 进程在运行，但 DSH 的 CUA 原生助手不可用，无法通过已授权路径操作
微信窗口；本轮没有改用 AppleScript/脚本输入等旁路，因此**没有发送微信消息**。微信通知
项未完成，请以本回执和最终回复作为交付通知。

- 核心结果：`pigeond` Wave 1 已实现，42 个 race 测试全过，五条验收命令 exit 0，本地 commit
  `2cf315a`（代码/验收目标）与直接后继的 docs-only 回执提交（以 `git log -2` 为准）。
- 回执路径：`docs/evidence/wave1/HANDOFF_REPORT.md`

## 10. 后续 GitHub 推送与历史脱敏（用户授权后补记）

初始交付完成后，用户给出项目 GitHub 地址 `https://github.com/CRASI-AI/pigeon`，并明确授权：
1. 将该私有库作为 `origin` 并推送 `main`；
2. 对入库文档执行全量脱敏（清除本机用户名路径、个人姓名、GitHub 账号名、具体余额/金额数字、关联工作区名与设备型号编码），按方案 A 重建干净的 3 提交历史，并执行 `git push --force-with-lease origin main` 覆盖远端历史，确保私有库历史零敏感残留。

代码树与原始 Wave 1 验收提交完全一致（`git diff` 零代码差异），并在脱敏历史重建后重新运行 `go test -race -count=1 ./...` 复核 42 项测试全绿。
