# Pigeon Phase 1a · Wave 2 — HANDOFF REPORT

> **结论：COMPLETED（本地）。** 双端同步 HTTP/WS API、一次性设备配对与撤销、零依赖 `magpie` 原生 QuotaProvider、脱敏 MCP 接入模板，以及 `-race` 单测与真实双进程双设备 E2E 闭环均已通过。
> 日期：2026-12-25（Asia/Shanghai）
> 工作目录：`~/Workspaces/Pigeon`
> 本轮没有执行微信通知，也没有执行 `git push`。

## 1. 交付标识

| 项目 | 值 |
|---|---|
| 任务开始时 HEAD（先决核对） | `43e37527bdd565d3215ed528bb307d89ed93809d`（短 `43e3752`），工作区干净 |
| Wave 1 代码基线 | `2cf315a3dc32fe3565dc1b497bce3ccce128f329`（短 `2cf315a`） |
| **Wave 2 实现 commit SHA** | `2446f3e53e7068b8083671dfd8de3a293f9f95aa`（短 `2446f3e`） |
| 本回执 | `docs/evidence/wave2/HANDOFF_REPORT.md`：由实现 commit 的 docs-only 后续提交收录（最终 HEAD 以 `git log -1` 为准） |
| Go module / 工具链 | `pigeon` / `go1.27.5 darwin/arm64` |
| 内嵌 SQLite | `3.54.1`（`modernc.org/sqlite v1.64.0`，未变） |
| 变更规模 | 27 files changed, 6206 insertions(+), 45 deletions(-) |

## 2. 验收命令完整原始输出

以下 5 条命令均在 `~/Workspaces/Pigeon` 下、在 **Wave 2 实现 commit `2446f3e`** 的工作区上按任务原文执行；5 条退出码均为 `0`。输出为 stdout+stderr 合并的原始结果，未删节（空输出单独标注）。

### 2.1 `go version`（exit 0）

```text
go version go1.27.5 darwin/arm64
```

### 2.2 `go vet ./...`（exit 0）

stdout / stderr 合计 0 字节，原始输出为空：

```text

```

### 2.3 `go test -race -count=1 -v ./...`（exit 0）

共 64 个 `=== RUN` / 64 个 `--- PASS` / 0 个 `--- FAIL`，8 个有测试的包全部 `ok`。完整原始输出：

```text
?   	pigeon/cmd/pigeond	[no test files]
=== RUN   TestValidateBindAddrRules
--- PASS: TestValidateBindAddrRules (0.00s)
=== RUN   TestHTTPAuthPairingAndSnapshot
--- PASS: TestHTTPAuthPairingAndSnapshot (0.06s)
=== RUN   TestHTTPEventsPaginationAndArtifactPreview
--- PASS: TestHTTPEventsPaginationAndArtifactPreview (0.11s)
=== RUN   TestWebSocketReplayLiveAndRevocation
--- PASS: TestWebSocketReplayLiveAndRevocation (0.08s)
=== RUN   TestStopBroadcastAdvancesEpochAndIsIdempotent
--- PASS: TestStopBroadcastAdvancesEpochAndIsIdempotent (0.09s)
=== RUN   TestCommandsHTTPAndQuotaNonBlocking
--- PASS: TestCommandsHTTPAndQuotaNonBlocking (0.10s)
=== RUN   TestWave2DualProcessDualDeviceClosedLoop
--- PASS: TestWave2DualProcessDualDeviceClosedLoop (1.59s)
=== RUN   TestServeDefaultsHTTPOff
--- PASS: TestServeDefaultsHTTPOff (0.70s)
PASS
ok  	pigeon/internal/api	4.215s
=== RUN   TestCoreHasNoHarnessModelCoupling
--- PASS: TestCoreHasNoHarnessModelCoupling (0.35s)
=== RUN   TestDependencySurfaceIsMinimal
--- PASS: TestDependencySurfaceIsMinimal (0.00s)
=== RUN   TestMCPIsStatelessAndDoesNotWriteLogsToStdout
--- PASS: TestMCPIsStatelessAndDoesNotWriteLogsToStdout (0.10s)
=== RUN   TestWave2NetworkBoundaryIsConfinedToAPI
--- PASS: TestWave2NetworkBoundaryIsConfinedToAPI (0.09s)
=== RUN   TestQuotaBoundaryIsReadOnlyAndIsolated
--- PASS: TestQuotaBoundaryIsReadOnlyAndIsolated (0.01s)
=== RUN   TestWave2RedactionGuard
--- PASS: TestWave2RedactionGuard (1.19s)
=== RUN   TestSecurityMechanismsArePresent
--- PASS: TestSecurityMechanismsArePresent (0.00s)
PASS
ok  	pigeon/internal/archguard	3.126s
=== RUN   TestAskHumanBlocksOutsideTxAndDecisionWakes
--- PASS: TestAskHumanBlocksOutsideTxAndDecisionWakes (0.08s)
=== RUN   TestAskHumanTimeoutIsPendingAndGateWaitWakes
--- PASS: TestAskHumanTimeoutIsPendingAndGateWaitWakes (0.13s)
=== RUN   TestCancelledWaitsReturnPendingNeverApproval
--- PASS: TestCancelledWaitsReturnPendingNeverApproval (0.10s)
=== RUN   TestRejectedGateCannotBeReopenedAutomatically
--- PASS: TestRejectedGateCannotBeReopenedAutomatically (0.08s)
=== RUN   TestReportDoneDoesNotClosePendingHumanGate
--- PASS: TestReportDoneDoesNotClosePendingHumanGate (0.07s)
=== RUN   TestConcurrentDecideOnlyFirstExpectedRevWinsAndConsumeOnce
--- PASS: TestConcurrentDecideOnlyFirstExpectedRevWinsAndConsumeOnce (0.07s)
=== RUN   TestDecideMsgIDReplaysOriginalDecisionAndRejectsDigestChange
--- PASS: TestDecideMsgIDReplaysOriginalDecisionAndRejectsDigestChange (0.07s)
=== RUN   TestReportIdempotencyConflictAndStrictJSON
--- PASS: TestReportIdempotencyConflictAndStrictJSON (0.07s)
=== RUN   TestArtifactSecureCopyAndRejections
--- PASS: TestArtifactSecureCopyAndRejections (0.09s)
=== RUN   TestSessionSingleTurnLockAndTurnBudget
--- PASS: TestSessionSingleTurnLockAndTurnBudget (0.06s)
=== RUN   TestLimitsCanOnlyTighten
--- PASS: TestLimitsCanOnlyTighten (0.04s)
=== RUN   TestLedgerAppendAndSupersede
--- PASS: TestLedgerAppendAndSupersede (0.03s)
=== RUN   TestOperationsAreShortAndNeverLeakArtifactPath
--- PASS: TestOperationsAreShortAndNeverLeakArtifactPath (0.05s)
=== RUN   TestCausedByCannotCrossSessionsOrUseAdminDecisionAsParent
--- PASS: TestCausedByCannotCrossSessionsOrUseAdminDecisionAsParent (0.05s)
=== RUN   TestHandoffFoldbackStopsFirstThenCanContinueOnlyWithEvidence
--- PASS: TestHandoffFoldbackStopsFirstThenCanContinueOnlyWithEvidence (0.22s)
=== RUN   TestHandoffDefaultDepthBudgetIsFour
--- PASS: TestHandoffDefaultDepthBudgetIsFour (0.16s)
=== RUN   TestHandoffDefaultCountBudgetIsEight
--- PASS: TestHandoffDefaultCountBudgetIsEight (0.24s)
=== RUN   TestHandoffHeldByPendingGateDoesNotConsumeBudget
--- PASS: TestHandoffHeldByPendingGateDoesNotConsumeBudget (0.07s)
=== RUN   TestLeaseFenceMonotonicOwnershipExpiryAndRelease
--- PASS: TestLeaseFenceMonotonicOwnershipExpiryAndRelease (0.11s)
=== RUN   TestKillSwitchPersistsInvalidatesAndRearm
--- PASS: TestKillSwitchPersistsInvalidatesAndRearm (0.12s)
=== RUN   TestRecoverExpiresGatesLeasesAndCleansTempObjects
--- PASS: TestRecoverExpiresGatesLeasesAndCleansTempObjects (0.13s)
=== RUN   TestPairingIsOneTimeExpiringAndStoresOnlyHashes
--- PASS: TestPairingIsOneTimeExpiringAndStoresOnlyHashes (0.04s)
=== RUN   TestSnapshotAndEventsPagination
--- PASS: TestSnapshotAndEventsPagination (0.05s)
=== RUN   TestArtifactPreviewTruncationDigestAndPathIsolation
--- PASS: TestArtifactPreviewTruncationDigestAndPathIsolation (0.05s)
=== RUN   TestAskHumanFinalReceiptUsesLatestDecisionEventSeq
--- PASS: TestAskHumanFinalReceiptUsesLatestDecisionEventSeq (0.04s)
=== RUN   TestDeviceCommandRoutingIdempotencyAndRevisions
--- PASS: TestDeviceCommandRoutingIdempotencyAndRevisions (0.08s)
PASS
ok  	pigeon/internal/core	3.734s
=== RUN   TestPigeondServeAndMCPRealStdioJSONRPC
--- PASS: TestPigeondServeAndMCPRealStdioJSONRPC (1.96s)
=== RUN   TestUncleanServeExitFreezesNextStartup
--- PASS: TestUncleanServeExitFreezesNextStartup (0.78s)
PASS
ok  	pigeon/internal/mcp	4.210s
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
ok  	pigeon/internal/protocol	1.380s
=== RUN   TestAgyProviderParsesNativeBucketsAndProxyEnv
--- PASS: TestAgyProviderParsesNativeBucketsAndProxyEnv (0.00s)
=== RUN   TestAgyTimeoutMalformedAndEmptyAreHonestUnavailable
--- PASS: TestAgyTimeoutMalformedAndEmptyAreHonestUnavailable (0.03s)
=== RUN   TestCodexProviderReadsLatestRateLimitsAndToleratesPartialTail
--- PASS: TestCodexProviderReadsLatestRateLimitsAndToleratesPartialTail (0.02s)
=== RUN   TestCodexProviderMissingOrNoRateLimitsIsUnavailable
--- PASS: TestCodexProviderMissingOrNoRateLimitsIsUnavailable (0.00s)
=== RUN   TestAggregatorIsNonBlockingTimesOutAndServesStale
--- PASS: TestAggregatorIsNonBlockingTimesOutAndServesStale (0.04s)
=== RUN   TestAggregatorEmptyProviderIsUnconfiguredAndImmediate
--- PASS: TestAggregatorEmptyProviderIsUnconfiguredAndImmediate (0.00s)
PASS
ok  	pigeon/internal/quota	1.480s
=== RUN   TestOpenRequiresWALForeignKeysFullAndBoundedBusy
--- PASS: TestOpenRequiresWALForeignKeysFullAndBoundedBusy (0.03s)
=== RUN   TestEmbeddedSQLiteVersionAndSchemaTables
    store_test.go:70: embedded SQLite version: 3.54.1
--- PASS: TestEmbeddedSQLiteVersionAndSchemaTables (0.03s)
=== RUN   TestSchemaMigrationIsIdempotentAcrossReopen
--- PASS: TestSchemaMigrationIsIdempotentAcrossReopen (0.07s)
=== RUN   TestPartialUniqueIndexesAndForeignKeys
--- PASS: TestPartialUniqueIndexesAndForeignKeys (0.06s)
=== RUN   TestSchemaV2MigratesForwardFromV1
--- PASS: TestSchemaV2MigratesForwardFromV1 (0.06s)
PASS
ok  	pigeon/internal/store	1.512s
=== RUN   TestPrivateSocketPermissionsHealthAndSingleInstanceLock
--- PASS: TestPrivateSocketPermissionsHealthAndSingleInstanceLock (0.06s)
=== RUN   TestUDSAdminAndRPCBusinessFlow
--- PASS: TestUDSAdminAndRPCBusinessFlow (0.08s)
=== RUN   TestRunningMarkerDetectsUncleanExitAndSupportsCleanRemoval
--- PASS: TestRunningMarkerDetectsUncleanExitAndSupportsCleanRemoval (0.01s)
PASS
ok  	pigeon/internal/uds	1.913s
?   	pigeon/internal/uds/client	[no test files]
```

### 2.4 `go build -o /tmp/pigeond-wave2 ./cmd/pigeond && /tmp/pigeond-wave2 --help && /tmp/pigeond-wave2 serve --help && /tmp/pigeond-wave2 admin help && rm -f /tmp/pigeond-wave2`（exit 0）

```text
pigeond — Pigeon Phase 1a Wave 2 local Hub

Usage:
  pigeond serve --data-dir <dir> [--http-addr <loopback-or-private-ip:port>]
      Start the single-instance Hub (SQLite WAL + private UDS at <dir>/pigeond.sock).
      HTTP/WS sync API is OFF unless --http-addr is given; wildcard binds are rejected.
  pigeond mcp --socket <path>
      Start the stateless stdio MCP server. Capability token is read from PIGEON_TOKEN.
  pigeond admin <command> --socket <path> [flags]
      Commands: create-mission, create-run, attach-observe, pair, devices,
      revoke-device, update-device-apns, decide, stop, rearm.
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
Usage: pigeond serve --data-dir <dir> [--http-addr <host:port>]

Starts one local Hub: instance lock, SQLite WAL kernel, crash recovery scan,
and private Unix-domain socket at <dir>/pigeond.sock (directory 0700, socket
0600). State, including stopped=true after a Kill, survives restart.

The HTTP/WebSocket sync API is disabled unless --http-addr is supplied. That
address must be loopback or an explicit private unicast IP (RFC1918, Tailscale
100.64.0.0/10, or IPv6 ULA); wildcard 0.0.0.0, :: and empty-host binds are
rejected before any socket is opened. --agy-proxy and --codex-sessions-dir are
optional native quota source settings. The quota cache is refreshed in the
background and never blocks the control plane.
pigeond admin — local-only operations over the private UDS / Hub database

Usage:
  pigeond admin create-mission --socket <path> --title <title> --workspace-key <key> [--template-ref <ref>]
  pigeond admin create-run --socket <path> --mission-id <id> [--policy-ref <ref>] [--scope-ref <ref>] [--baseline-ref <ref>] [--limits '<json>']
  pigeond admin attach-observe --socket <path> --mission-id <id> --run-id <id> --slot <slot> [--actor-id <id>] [--native-ref <ref>] [--binding-ref <ref>] [--ttl-seconds <n>]
  pigeond admin pair --socket <path> [--ttl-seconds <n>] [--name <name>] [--platform macos|ios]
      Print a one-time pairing code (<=180s TTL) and its expiry; the code is never logged.
  pigeond admin devices --socket <path>
      List paired devices without token material.
  pigeond admin revoke-device --socket <path> --device-id <id>
      Revoke one device; its active WebSocket is dropped promptly.
  pigeond admin update-device-apns --socket <path> --device-id <id> --apns-token <token>
      Store/clear the APNs token (no push is sent in Wave 2).
  pigeond admin decide --socket <path> --gate-id <id> --expected-rev <n> --subject <sha256> --decision approve|reject [--msg-id <id>] [--reply-text <text>] [--selected-option <text>] [--decider-id <id>]
  pigeond admin stop --socket <path> [--reason <text>]
  pigeond admin rearm --socket <path> --epoch <current-epoch>
  pigeond admin help

All commands print {"ok":true,"result":...} on stdout. A business rejection prints
{"ok":false,"error":{...}} on stderr and exits 1. Tokens are returned only by
attach-observe (capability token) and pair completion (device bearer token); the
Hub stores only SHA-256 digests. Device commands are authenticated over HTTP.
```

### 2.5 `git status --short && git log -3 --oneline`（exit 0）

`git status --short` 无输出（工作区干净）；原始输出的后 3 行为：

```text
2446f3e feat(wave2): add dual-end sync API, pairing and native quota providers
43e3752 docs(wave1): add sanitized acceptance handoff report
2cf315a feat(wave1): implement pigeond kernel, UDS MCP, and guards
```

## 3. 精确文件清单（27 个，全部在本任务白名单内）

```text
M	cmd/pigeond/main.go
A	docs/templates/mcp-wiring.md
M	go.mod
M	go.sum
A	internal/api/api_test.go
A	internal/api/e2e_test.go
A	internal/api/helpers_test.go
A	internal/api/server.go
A	internal/api/ws.go
M	internal/archguard/archguard_test.go
M	internal/core/ask.go
A	internal/core/commands.go
A	internal/core/devices.go
M	internal/core/gate.go
M	internal/core/hub.go
A	internal/core/sync.go
A	internal/core/wave2_test.go
A	internal/protocol/sync.go
A	internal/quota/aggregator.go
A	internal/quota/agy.go
A	internal/quota/codex.go
A	internal/quota/quota.go
A	internal/quota/quota_test.go
M	internal/store/schema.go
M	internal/store/store.go
A	internal/store/sync.go
A	internal/store/wave2_test.go
```

- 未触碰 `docs/phase0/`、`docs/architecture-baseline-v1.md`、`docs/evidence/wave1/HANDOFF_REPORT.md`。
- 未修改 `internal/uds`、`internal/mcp` 已有实现；白名单外无改动。
- 暂存使用显式路径清单，未用 `git add -A` / `git add .`；未 `git push`。
- 实现了 `internal/store` 的 `user_version` 1 → 2 向前兼容迁移（新增 `pairings` 表），历史 `schemaV1` DDL 原样未动。

## 4. 依赖版本变化

| 依赖 | 前 | 后 | 说明 |
|---|---|---|---|
| `github.com/coder/websocket` | — | `v1.8.17`（直接 require） | 本轮唯一新增直接依赖；WebSocket 服务/客户端仅在 `internal/api` 使用 |
| `github.com/modelcontextprotocol/go-sdk` | `v1.9.1` | `v1.9.1` | 未变 |
| `golang.org/x/sys` | `v0.49.0` | `v0.49.0` | 未变 |
| `modernc.org/sqlite` | `v1.64.0` | `v1.64.0` | 未变 |
| 其余 indirect 依赖 | — | 未变 | `go.sum` 仅新增 `coder/websocket` 的两行校验和 |

`go.mod` 的直接依赖集合精确为 4 个：`github.com/coder/websocket`、`github.com/modelcontextprotocol/go-sdk`、`golang.org/x/sys`、`modernc.org/sqlite`（由 `internal/archguard/archguard_test.go` 机械校验）。未引入 `magpie`、厂商 SDK 或其它重型组件。

## 5. 实现摘要

### 5.1 store（SQLite 唯一真相源）

- `internal/store/schema.go`：`currentSchemaVersion = 2`；新增只增不改的 `pairings` 表（只存配对码 SHA-256、TTL、一次性 `used_at`）。`schemaV1` 历史字符串未改。
- `internal/store/sync.go`：单读事务 `Queries.Snapshot`（control + missions + active sessions + open gates + high_water）；`EventsAfterPage`（`seq` 游标分页 + high_water + has_more）；`ListActiveSessions`；`ListMessagesByMissionLimit`；`EventSeqForEntityRev`；devices 读写/撤销/APNs 更新/触摸、pairings 插入/一次性消费。既有 messages/artifacts/gates 查询 DAO 保持可用。
- `internal/store/store.go`：迁移改为按版本逐段执行（v1 → v2 可向上兼容）；现有数据库升级后保留旧数据。

### 5.2 core（领域）

- `internal/core/sync.go`：`Snapshot`（单读事务 DTO）、`EventsAfter`（游标页 + 高水位）、`ArtifactPreview`（仅读 Hub 私有对象区、正则校验对象 ID、全对象 SHA-256 复核 + 预览 SHA-256、UTF-8 安全截断、无宿主路径）、`PostMessage`。
- `internal/core/devices.go`：`CreatePairing` / `CompletePairing`（一次消费、TTL ≤ 180s、24 字节随机配对码、明文只返回一次、只存 SHA-256）/ `AuthenticateDevice` / `RevokeDevice` / `ListDevices` / `UpdateDeviceAPNS` / `DeviceActive`；`SetDeviceRevokedHandler` 供 API 立即踢断活跃 WS。
- `internal/core/commands.go`：统一命令路由 `HandleDeviceCommand`；动作 `create_mission` / `post` / `dispatch` / `decide` / `rearm`；统一 `(device principal, msg_id)` 幂等，同摘要重放、异摘要/异动作 `ID_CONFLICT`；`expected_rev` 乐观并发（`create_mission` 为 0，`post`/`dispatch` 用 mission.rev，`decide` 用 gate.rev，`rearm` 用 control.rev + expected_epoch）。
- `dispatch` 只创建受控 `run` 与 `state=queued` 的意图 operation，不触发任何下行 Adapter。
- `internal/core/ask.go`：阻塞 `ask_human` 被决策唤醒后，最终回执的 `event_seq` 改为该 gate 最新决策事件的 seq（`gateDecisionEventSeq`），不再返回 `gate.created` 的旧 seq。
- `internal/core/gate.go`：决策幂等按 principal 分离（本地 admin 与设备命令各用独立命名空间），不改变既有门禁状态机。
- `internal/core/hub.go`：新增命令串行锁、撤销 hook 字段。

### 5.3 internal/api（双端 HTTP/WS 控制面）

- 全部 `/v0/*` 路由：`GET /v0/snapshot`、`GET /v0/events`、`GET /v0/events/ws`、`GET /v0/artifacts/{id}`、`GET /v0/quotas`、`POST /v0/commands`、`POST /v0/stop`、`POST /v0/pair/complete`。
- 除 `POST /v0/pair/complete` 外全部要求 `Authorization: Bearer <device-token>`；未配对/错 Token/已撤销均 401；路由鉴权由 archguard 机械检查。
- WS：先用 `wakeChan` 登记唤醒再按 `after` 回放（先 `hello` 带 stream_id/high_water/after，再批量 events 帧），随后实时增量；`heartbeat` 帧带 high_water；每轮对设备活跃位复查，系统另以 100ms 撤销巡检兜底。`Hub.RevokeDevice` 同进程调用通过 hook 立即 `CloseNow`。
- `POST /v0/stop` 独立优先入口，直接调用 `Hub.Stop`（无命令队列、无 expected_rev 门槛），幂等推进 epoch，事件 `control.stopped` 经事件流广播到活跃 WS。
- `ValidateBindAddr` 硬拒绝 `0.0.0.0`、`::`、空主机、公网、多播、链路本地地址；仅接受回环、RFC1918、IPv6 ULA、Tailscale `100.64.0.0/10`。
- 默认关闭：`serve` 不传 `--http-addr` 时绝不创建 HTTP 监听（运行时测试 + 源码默认值守卫均通过）。

### 5.4 internal/quota（零依赖只读额度）

- 冻结单方法 `Provider.Snapshot(ctx) protocol.QuotaSnapshot`；统一结构 `{slot, provider, status, windows[], balance?, sampled_at, expires_at, source, note?}`。
- `agy.go`：调用 `agy usage --json`，解析 `command.data.groups[].buckets[]` 的 weekly / 5h `remaining_fraction` 与 `reset_time`；支持可注入 `ExecRunner` 做纯离线单测；可选 proxy 仅注入子进程环境（HTTP_PROXY/HTTPS_PROXY/ALL_PROXY + 子进程 NO_PROXY 合并），全包无 `os.Setenv`，不污染进程全局 `NO_PROXY`。
- `codex.go`：只读扫描最新 rollout JSONL，从文件尾部倒序找最新 `event_msg/token_count.rate_limits`（primary/secondary used_percent + window_minutes + resets_at），零网络、零凭据，容忍尾部半行。
- `aggregator.go`：非阻塞 `Snapshot()` 只读互斥缓存；后台刷新带 3s 上限短超时；失败时已成功的窗口降级为 `stale`，无缓存则 `unavailable`；`EmptyProvider` / 空 provider 永不阻塞主链路。
- DSF 与 M4 在 `cmd/pigeond/main.go` 的 slot 装配中显式使用 `EmptyProvider`，诚实返回 `status="unconfigured"`，不读取 magpie 余额冒充。

### 5.5 CLI 与模板

- `pigeond serve` 新增 `--http-addr`（默认空 = 关闭）、`--agy-proxy`、`--codex-sessions-dir`。
- `pigeond admin` 新增 `pair`、`devices`、`revoke-device`、`update-device-apns`（只写 `devices.apns_token` 字段；不发送 APNs 外网推送）。
- `docs/templates/mcp-wiring.md`：DSF（`~/.dsh/profiles/desktop/cordis.patch.yml`）、Codex（`~/.codex/config.toml`）、Antigravity（`~/.gemini/config/mcp_config.json`）挂载 `pigeond mcp --socket <path>` 的脱敏模板（全部占位符/`~` 路径）、手工自检命令与安全边界。

### 5.6 archguard（Wave 2 边界守卫）

- 直接依赖精确 4 个。
- `internal/core` 无具名 Harness/模型耦合，不得导入 `api`/`mcp`/`quota`，仍禁止 `net/http`/`os/exec`/`database/sql`。
- `internal/mcp` 传递依赖仍无 `store`/`core`/`api`/`quota`/`sqlite`/`websocket`。
- `internal/quota` 仅允许 stdlib + `protocol`，禁止 `core/store/api/mcp`；无 `os.Setenv`/`os.Unsetenv`；强制单方法 Provider 接口与 `EmptyProvider`/unconfigured 字面。
- 网络边界收敛到 `internal/api`；`/v0` 路由除 pair completion 外全部必须包 `s.authed(...)`。
- 仓库脱敏扫描：`internal/archguard/archguard_test.go` 扫描 Wave 2 代码/测试夹具/模板/回执（运行时从 home 推导本机用户名，不把用户名写进仓库），拒绝绝对 home 路径、用户名、邮箱/账号、硬件型号编码、具体货币金额与账户余额等脱敏红线；基线文档不在扫描集合内。

## 6. 测试覆盖（本轮新增）

| 包 | 新增测试要点 |
|---|---|
| `internal/api` | `TestValidateBindAddrRules`（允许回环/私网，拒绝 0.0.0.0、::、空主机等）；`TestHTTPAuthPairingAndSnapshot`（401、配对码一次消费、设备 token）；`TestHTTPEventsPaginationAndArtifactPreview`（游标分页、截断、SHA-256、非法 ID、无宿主路径）；`TestWebSocketReplayLiveAndRevocation`（实时推进、断线 `after=seq` 零丢、撤销即断+拒重连）；`TestStopBroadcastAdvancesEpochAndIsIdempotent`（epoch 推进、control.stopped 广播、幂等）；`TestCommandsHTTPAndQuotaNonBlocking`（非阻塞 quota 缓存/超时降级、create_mission/post/dispatch/stale/rearm）；`TestWave2DualProcessDualDeviceClosedLoop`（真实 serve+mcp、双设备双 WS、ask_human 阻塞→HTTP approve→event_seq 一致→双 WS 同 gate.changed→撤销 iPhone 即断）；`TestServeDefaultsHTTPOff`（不传 `--http-addr` 无 TCP 监听）。 |
| `internal/core` | 一次性配对/过期/只存哈希；Snapshot 单事务 + events 分页；ArtifactPreview 截断/摘要/篡改检测/非法 ID/路径隔离；ask_human 最终 EventSeq 为最新决策；统一设备命令幂等、expected_rev、dispatch 只排队、rearm、撤销后拒绝。 |
| `internal/quota` | agy 正常 groups/buckets 解析、代理子进程环境不污染全局 `NO_PROXY`、超时/坏 JSON/空 buckets 降级；codex 最新 rate_limits + 尾部半行、缺失/无配置降级；Aggregator 非阻塞预热、超时 stale、EmptyProvider unconfigured。 |
| `internal/store` | `TestSchemaV2MigratesForwardFromV1`：v1 数据保留、v2 pairings 表可用的向前兼容迁移。 |
| `internal/archguard` | 依赖/包边界、网络边界、路由鉴权、quota 隔离、脱敏红线扫描。 |

与 Wave 1 既有测试合并后：**64** 个测试 RUN / PASS，`-race` 全绿；失败 0。

## 7. 未执行项与风险说明

1. **未做（按任务边界，属 Wave 3/4）**：SwiftUI macOS/iOS 客户端、Tailscale Serve/TLS 实网联调、APNs 实际外网推送（仅保留 `devices.apns_token` 更新入口）、自建 mTLS CA、Harness 下行控制 Adapter、上下文一键换血。没有发送任何微信通知，也没有 `git push`。
2. **真实 Harness 未触碰**：本机 `~/.dsh`、`~/.codex`、`~/.gemini`、`~/.minimax`、magpie、Xcode、Tailscale 配置均未读改；`docs/templates/mcp-wiring.md` 仅模板。E2E 子进程用临时 `--codex-sessions-dir` 并把 `PATH` 置空，避免调用真实 `agy`。
3. **Quota 真机验证待补**：agy 解析器与 codex 扫描器只用可注入的离线 fixture 验证；未在本轮真实调用 `agy usage --json` / 读取真实 rollout。真实 JSON 若与冻结的 `command.data.groups[].buckets[]` / `rate_limits` 字段形状漂移，Provider 会诚实降级为 `unavailable`（不会阻塞主链路）；建议首次真机启用时以 `GET /v0/quotas` 人工核对。
4. **设备管理的本地实现路径**：为严守文件白名单，`internal/uds` 未改；`pigeond admin pair|devices|revoke-device|update-device-apns` 通过 `--socket` 同目录的 0700 数据目录中的 SQLite 直接读写（本地目录权限 + 0600 DB）。同进程 `Hub.RevokeDevice` 的 hook 会立即切断 WS；跨进程的 admin 撤销由 API 的 100ms 设备活跃巡检（以及按事件唤醒后复查）生效——E2E 实测在 3s 上限内通过（实际毫秒级）。这是一个明确的设计折中。
5. **安全边界**：HTTP/WS 为回环/单播私网上的明文 HTTP；TLS 由 Wave 3 的 Tailscale Serve 终止，本轮未做 TLS 联调。`--http-addr` 默认关闭；绑定校验拒绝通配/公网/多播/链路本地。设备 token 明文仅在 `pair/complete` 响应返回一次，库中仅 SHA-256；配对码同样只存 SHA-256。
6. **接口动作集**：按任务清单实现 `create_mission / post / dispatch / decide / rearm`；未实现 `refresh` 命令（任务清单未列），quota 仅由后台定时刷新。`expected_rev` 的语义按 §5.2/协议注释执行（`create_mission` 固定 0）。
7. **验收时点**：§2 的原始输出取自实现 commit `2446f3e` 之后、本回执 docs-only 提交之前；验收后仅新增本回执文件并以 docs-only commit 收录（最终 HEAD 以 `git log -1` 为准）。工作区随后应为干净。
8. **无已知失败/阻塞项**；未执行项均为任务明确划入后续波次或本轮禁止的范围。

## 8. 提交纪律

- 先核对基线：`git rev-parse --short HEAD` = `43e3752`，`git status --short` 为空。
- 仅按精确路径 `git add -- ...` 暂存 27 个文件，无 `git add -A` / `git add .`，无 `git push`。
- 本地提交序列：`2446f3e`（Wave 2 实现）→ 本回执的 docs-only 提交。
