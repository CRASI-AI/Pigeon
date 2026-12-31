4 份并行探查全部返回并已逐点交叉校验。以下是完整测绘结果。

---

# Pigeon 架构事实测绘报告

**基线**：`develop @ f088edd`，工作区干净（`git status --porcelain` 无输出）。
**性质**：严格只读。未创建/修改/删除任何文件，未运行 `go build`/`go test`/`swift test`（避免写缓存与产物）。行号取自当前工作树；文件行数为 `wc -l`。
**核验标注**：✅ = 我本人直接读取/grep 核实；🔎 = 子任务产出、已由我抽查关键行核实；⚠️ = 推断/待验证。

---

## 0. 结论摘要

1. **8 个 Go 热点文件全部可在「同包内拆文件」，但绝大多数不能拆成独立包**：`gates.go` 依赖同包 12 个文件的 36 个符号、同时被 8 个文件反向依赖；`providers.go` 与 `history.go` 共享 9 个私有符号，实质是一个模块的两半。
2. **存在跨文件锁契约**：`gates.go` 的工作区/派发/审批三条命令路径的串行化依赖 `commands.go:99` 的 `h.cmdMu`，`gates.go` 内部没有任何 `cmdMu` 引用——拆文件时这条隐式契约必须显式保留。
3. **新增第 5 个引擎要碰 42 个触点**，其中 8 类是「必须新增的适配代码」，其余约 25 处是「本不该改却被迫修改的公共编排」——引擎名硬编码在 6 个 Go 文件 + 7 个 Swift 文件的 switch/别名表里，且**别名集合彼此不一致**（已核实：`main.go` 额度分支认 `deepseek/minimax`，遥测分支不认）。
4. **跨包重复实现已成体系**：`quota/aggregator.go` 与 `telemetry/aggregator.go` 是近乎镜像的双胞胎（9 个同名方法）；只读 SQLite 打开、zstd 寻路、JSONL 扫描、别名归一化、截断语义各有 2–7 份副本。
5. **Apple 端是单一 `ObservableObject` 扇出**：44 个 `@Published` 全在 `PigeonStore.swift:44-87`，所有视图（含每一行 `MessageRow`）用 `@ObservedObject` 观察同一个 store；每个 WS 心跳帧至少触发 3 次发布（`state`/`connectionState`/`lastSyncedAt`），且有 7 个 `@Published` 在 UI 侧零消费者。
6. **测试无并发、无短模式**：Go 侧 280 个 `func Test`（30 个文件）**零 `t.Parallel()`、零 `testing.Short()`、零 `TestMain`、零 build tag**；Swift 侧 194 个 `func test`（12 个文件）。核心 gate/dispatch 逻辑只能靠「临时 SQLite + 完整 Hub」集成测试覆盖。

---

## 1. 后端（Go）巨石文件内部职责切片图

> 方法：对每个文件提取顶层符号骨架 → 按章节注释与符号起点划区块 → 用符号名正则回扫全文件，计算「区块 → 区块」引用边与「被 ≥2 个区块共享的私有符号」。✅ 全部为本人计算。

### 1.1 `internal/core/gates.go`（2438 行，63 个顶层声明 / 57 个函数，11 个区块）

| 区块 | 行号 | 行数 | 职责 | 关键符号（起点行） |
|---|---|---|---|---|
| B1 hooks | 21–102 | 82 | 派发/停止/议题结束回调注册与触发 | `SetDispatchHook`:36 `SetStopHook`:42 `SetMissionEndedHook`:48 `hasDispatchHook`:54 `fireDispatch`:60 `fireStopHook`:76 `fireMissionEnded`:87 |
| B2 workspace bindings | 103–393 | 291 | 工作区绑定投影/入参校验/增删改命令 | `workspaceBindingView`:105 `existingDirectory`:135 `normalizeWorkspaceInput`:148 `GetWorkspaceBinding`:200 `ListWorkspaceBindings`:224 `commandUpsertWorkspace`:245 `commandDeleteWorkspace`:333 |
| B3 handoff proposal | 394–793 | 400 | 交接派发提案：载荷解析、规范化、元数据、预算、写 gate | `parseHandoffDispatchPayload`:441 `normalizeHandoffProposal`:456 `handoffMetaRef`:536 `handoffPayloadFor`:553 `insertHandoffGateTx`:604 `ensureHandoffRunBudgetTx`:668 `ProposeHandoffDispatch`:737 |
| B4 elevated retry | 794–1069 | 276 | 一次性提权重试提案 | `elevatedRetryPrompt`:801 `elevatedRetryRunTx`:816 `ProposeElevatedRetryGate`:871 |
| B5 handoff consume | 1070–1280 | 211 | 批准后消费交接 gate → 派发作业 | `handoffResolvedNativeRef`:1070 `consumeHandoffDispatch`:1103 |
| B6 dispatch cmd | 1281–1759 | 479 | 派发命令：规范化、附件校验、摘要脱敏、事务写入、触发 hook | `normalizeDispatchPermission`:1281 `validateDispatchAttachmentsTx`:1330 `summarizeText`:1351 `truncatedUTF8`:1360 `redactedSessionRef`:1371 `dispatchCommand`:1410（**307 行**）`dispatchWorkspaceBindingTx`:1717 |
| B7 decide | 1760–1847 | 88 | 审批命令（消费 handoff / elevated gate） | `decideCommand`:1760 |
| B8 execution lifecycle | 1848–2111 | 264 | 执行会话生命周期 | `validateExecutionScope`:1859 `updateDispatchOperationTx`:1889 `finishExecutionSessionTx`:1909 `BeginExecution`:1935 `SetExecutionSessionNativeRef`:2043 `FinishExecution`:2086 |
| B9 lease | 2112–2129 | 18 | 租约协议投影（薄封装，委托 `lease.go`） | `AcquireWorkspaceLease`:2114 `ReleaseWorkspaceLease`:2126 |
| B10 progress/done/failed | 2130–2319 | 190 | 执行进度/完成/失败上报 | `ReportExecutionProgress`:2130 `storeExecutionMessageDoneTx`:2186 `ReportExecutionDone`:2225 `ReportExecutionFailed`:2269 |
| B11 artifact | 2320–2438 | 119 | 产物不可变落盘 | `StoreExecutionArtifact`:2320 `writeImmutableArtifact`:2406 |

**区块间耦合（27 条引用边，✅ 实测）**：
- 最强耦合对：B10→B8（`validateExecutionScope`×3、`updateDispatchOperationTx`×2、`finishExecutionSessionTx`×1）、B10→B6（`truncatedUTF8`×4、`summarizeText`×1）、B6→B3（`elevatedDispatchPayload`×2）、B7→B1/B3/B5/B6（4 条）。
- **被 ≥2 个区块共享的私有符号（14 个）**：`GetWorkspaceBinding`（B2/B4/B6/B8）、`summarizeText`（B3/B4/B6/B10）、`redactedSessionRef`（B3/B4/B6）、`validateExecutionScope`（B8/B10/B11）、`workspaceBindingView`/`normalizeWorkspaceInput`（B2/B6）、`handoffDispatchPayload`（B3/B5）、`elevatedDispatchPayload`（B4/B6）、`parseHandoffDispatchPayload`（B5/B7）、`normalizeDispatchPermission`（B5/B6）、`hasDispatchHook`（B5/B6）、`fireDispatch`（B6/B7）、`updateDispatchOperationTx`/`finishExecutionSessionTx`（B8/B10）。

**私有锁 / 事务 helper（拆分关键）**：
- **锁**：`gates.go` 自身只触碰 3 把 Hub 私有锁，全部在 B1（`dispatchHookMu`/`stopHookMu`/`missionEndedMu`，定义于 `hub.go:64-70`）。但 B2/B6/B7 的串行化**完全依赖另一个文件**：`commands.go:99-100` 持 `h.cmdMu` 后才分发到 `commandUpsertWorkspace`/`commandDeleteWorkspace`/`dispatchCommand`/`decideCommand`（`commands.go:127,129,448,452`）。`gates.go` 内 `cmdMu` 出现次数为 0。
- **事务**：8 个 `*Tx` 私有函数以 `q *store.Queries` 为参数，必须在单个 `h.st.Write` 闭包内调用：`insertHandoffGateTx`:604、`ensureHandoffRunBudgetTx`:668、`elevatedRetryRunTx`:816、`validateDispatchAttachmentsTx`:1330、`dispatchWorkspaceBindingTx`:1717、`updateDispatchOperationTx`:1889、`finishExecutionSessionTx`:1909、`storeExecutionMessageDoneTx`:2186。`h.st.Read/Write` 共 17 处（205,226,262,343,744,904,1107,1480,1762,1784,1799,1945,2047,2090,2145,2236,2287,2344）。
- **跨文件私有依赖（8 个文件反向依赖 gates.go）**：`truncatedUTF8`（`observer.go:328,331`、`sibling_context.go:98,150,159,161`）、`writeImmutableArtifact`（`observer.go:246`）、`workspaceBindingView`/`ListWorkspaceBindings`（`sync.go:67,72`）、`insertHandoffGateTx`/`handoffGateResult`/`normalizeHandoffProposal`（`handoff.go:169,221,223`）、`executionActorID`（`commands.go:263`）、`fireMissionEnded`（`commands.go:138`）、`DispatchHook`/`StopHook`/`MissionEndedHook`/`fireStopHook`（`hub.go:65,67,69,164`）。
- **正向同包依赖**：36 个符号来自 12 个文件（`hub.go` 8 个含 `marshalRaw`×38、`idOrError`×26；`gate.go` 6；`commands.go` 5；`wait.go` 4 含 `Broadcast`×13；`limits.go` 3；`admin.go`/`sync.go`/`lease.go` 各 2；`control.go`/`roles.go`/`ask.go`/`artifact.go` 各 1）。

**拆分结论**：同包拆成 5–6 个文件可行（建议切点：B1+B2 / B3+B5 / B4 / B6+B7 / B8–B11），前提是保留 `cmdMu` 契约与 8 个 Tx helper 的包内可见性；**拆成独立包不可行**（36 个正向 + 15 个反向符号依赖，且需导出 Hub 私有锁/notify/tokens）。

### 1.2 `internal/discovery/discovery.go`（2193 行，74 个声明 / 65 个函数，9 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| D1 options/scanner/Discover | 31–213 | 183 | `Options`:52 `Scanner`:66 `NewScanner`:71 `homeDir`:79 `isTCCProtectedPath`:94 `defaultPath`:121 `Discover`:141（4 provider 并发 + 5s 超时，`WaitGroup` 在 :172） |
| D2 project discovery + TCC | 214–1004 | 791 | `tccPolicy`:243 `DiscoverProjects`:307 `collectAgyProjects`:325 `scanAgySummaries`:435 `collectCodexProjects`:515 `collectDSHProjects`:639 `decodeDSHBucketPath`:693 `collectMCodeProjects`:748 `mergeDiscoveredProjects`:809 `isTemporaryPath`:932 `pathIsWithin`:955 `suggestWorkspaceKey`:966 |
| D3 workspace matching | 1005–1076 | 72 | `workspaceMatcher`:1007 `newWorkspaceMatcher`:1012 `hint`:1036 `canonicalPath`:1045 `matchesPath`:1057 |
| D4 redaction/format | 1077–1240 | 164 | `validSessionID`:1079 `isUUID`:1095 `shortSessionRef`:1114 `safeTitle`:1139 `safeTitleLimited`:1143 `stripLeadingTitleNoise`:1172 `formatTimestamp`:1189 `parseTimestamp`:1196 `walkCandidates`:1213 |
| D5 codex rollout | 1241–1437 | 197 | `discoverCodex`:1243 `readCodexFirstLine`:1281 `readCodexSessionIndex`:1323 `readCodexTitle`:1374 `codexUserText`:1401 |
| D6 DSH | 1438–1741 | 304 | `encodeDSHPath`:1440 `dshBucketNames`:1459 `discoverDSH`:1491 `lookPathZstd`:1568 `readDSHTitle`:1586 `extractDSHTitle`:1630 `dshUserText`:1651 `joinTextContent`:1712 `dshSourceIsUser`:1725 |
| D7 immutable sqlite | 1742–1921 | 180 | `openImmutableSQLite`:1744 `tableColumns`:1763 `selectColumn`:1782 `parseEpochMilliseconds`:1789 `parseSQLiteTime`:1811 `epochTime`:1844 `fileURIToPath`:1857 `parseWorkspaceURIs`:1887 |
| D8 mcode | 1922–2021 | 100 | `discoverMCode`:1924 |
| D9 agy summaries | 2022–2193 | 172 | `discoverAgy`:2029 `preferAgyDiscoveredSession`:2080 `scanAgySummariesDatabase`:2090 `agySessionOriginForDatabase`:2177 |

**耦合**：61 条区块间引用边。共享面最大的 5 个 helper：`defaultPath`（D2/D5/D6/D8/D9）、`formatTimestamp`（D2/D5/D6/D8/D9）、`validSessionID`/`shortSessionRef`（D5/D6/D8/D9）、`selectColumn`（D2/D8/D9，18 处调用）、`canonicalPath`（D2/D3/D6）。D7（SQLite helpers）被 D2/D8/D9 共 20 处调用，是事实上的公共底座。
**锁/事务**：**无锁**（`Scanner` 声明为不可变，:64-65）；唯一并发是 `Discover` 内 4 个 provider goroutine（:164-170 切片 + :172 `WaitGroup` + `discoveryTimeout`）。无事务。
**同包依赖：0**（包内仅 `discovery.go` + 2 个测试文件）→ **8 个文件里最容易拆包的一个**；但 8 个私有函数被测试直接调用（`encodeDSHPath`、`canonicalPath`、`safeTitle`、`extractDSHTitle`、`isTCCProtectedPath`、`suggestWorkspaceKey`、`parseTimestamp`，`discovery_test.go` 多处），拆包前必须先改测试。

### 1.3 `cmd/pigeond/main.go`（1208 行，31 个函数，6 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| M1 cli scaffold | 36–146 | 111 | `mainUsage`:38 `adminUsage`:70 `errReported`:103 `main`:105 `run`:119 `newFlagSet`:140 |
| M2 runServe | 147–473 | **327** | 唯一装配点：flag 定义 167–183、APNs 密钥读取校验 199–216、实例锁/DB/Hub/恢复 220–262、discovery+adapter+catalog 装配 283–311、observer 313–322、UDS 324–347、quota/telemetry/api 349–395、APNs client 397–437、信号与关停 439–473 |
| M3 apns preview | 474–537 | 64 | `dispatchAPNSPushEvent`:474 `resolveAPNSPreviewMode`:516 |
| M4 role seeds + entries | 538–654 | 117 | `defaultRoleSeeds`:538 `buildQuotaEntriesFromRoles`:567（引擎 switch 589–601）`buildTelemetryEntriesFromRoles`:613（引擎 switch 630–644） |
| M5 runMCP | 655–689 | 35 | `runMCP`:655 |
| M6 admin cli | 690–1208 | 519 | `runAdmin`:690 + 19 个 `admin*` 子命令（753–1208），走 `adminClient`:735 或 `localAdminHub`:1022 |

**耦合**：共享符号仅 3 个（`run`、`errReported`、`newFlagSet`）；`newFlagSet` 被 15 处调用、`adminUsage` 16 处。**无锁、无事务、无同包依赖**（单文件包）。M2 是全仓唯一的依赖装配点，M4 是引擎硬编码集中处。

### 1.4 `internal/adapter/manager.go`（1078 行，58 个声明 / 48 个函数，5 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| A1 interfaces + attachment | 17–125 | 109 | `Hub`:30 `EscalationProposer`:47 `attachmentResolver`:51 `siblingContextProvider`:58 `runningWorkspaceSessionFinder`:65 `imageExtension`:69 `materializeAttachmentDir`:84 `HookRegistrar`:120 |
| A2 manager core/lifecycle | 126–426 | 301 | `ManagerOptions`:126 `runHandle`:133（+4 个方法）`Manager`:173 `NewManager`:188 `normalizeProviderKind`:208 `Register`:221 `runner`:234 `Attach`:244 `RequestDrain`:279 `HandleDispatch`:352 `CancelAll`:398 `CancelMission`:410 |
| A3 execute + sandbox | 427–769 | 343 | `execute`:427（**184 行**）`sandboxContainsAny`:611 `detectSandboxBlockReason`:624 `activeConflict`:673 `runSafely`:708 `unsupportedEngineMessage`:745 |
| A4 lease/failure | 770–805 | 36 | `renewLease`:770 `reportFailure`:797 |
| A5 run sink | 806–1078 | 273 | `runSink`:808 + `OnSessionRef`:891 `OnProgress`:898 `emitProgress`:906 `OnArtifact`:940 `OnDone`:963 `OnFailed`:1036 `truncateUTF8Bytes`:1069 |

**锁**：`Manager.mu`:177 保护 `runners`/`runs`/`draining`/`onDrained`/`dispatchFinishedHook`；`runHandle.mu`:139 保护 `failCode`/`failDetail`/`nativeRef`。**A3/A4/A5 全部触碰这两把锁** → 三个区块不可独立成类型。
**耦合**：A3 是枢纽（→A1 5 个接口、→A2 5 个符号、→A4 2 个、→A5 8 个）；`reportFailure` 被 A3 调用 11 次。
**被引擎适配文件反向依赖**：`OnSessionRef`/`OnProgress`/`OnDone`/`OnArtifact`/`OnFailed`（`adapter.go:86-89`、`agy.go:235`、`codex.go:145`、`dsh.go:199`、`mcode.go:96-250`）、`emitProgress`（`agy.go:209,284,287`）、`truncateUTF8Bytes`（`agy.go:505-532`）→ **A5 与 4 个引擎文件强耦合**。

### 1.5 `internal/observer/providers.go`（1042 行，40 个声明 / 28 个函数，6 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| P1 types + resolver | 23–220 | 198 | `ObservedSnapshot`:35 `ProviderPaths`:45 `providerResolver`:89 `defaultProviderPaths`:104 `normalizeProviderKind`:164 `snapshot`:194（switch 208–214） |
| P2 shared file helpers | 221–344 | 124 | `fileStamp`:223 `scanLinesReverse`:230 `lineNumberAtOffset`:297 `openObservedSQLite`:328 |
| P3 agy | 345–543 | 199 | `agySnapshot`:358 `agyTranscript`:454 `agyFullTranscript`:503 |
| P4 codex | 544–781 | 238 | `codexSnapshot`:588 `findCodexPath`:613 `parseCodexSnapshot`:707 |
| P5 dsh | 782–940 | 159 | `dshSnapshot`:797 `findDSHPath`:822 `zstdBinary`:846 `parseDSHSnapshot`:871 |
| P6 mcode | 941–1042 | 102 | `mcodeSnapshot`:943 `isToolFinishReason`:1024 `intString`:1036 `int64String`:1040 |

**锁**：`providerResolver.mu`:90 保护**全部 6 个缓存 map + zstdChecked/zstdBin**；`snapshot`:205-206 与 `history.go`:218-219 都是整段持锁 → 四个 provider 区块共享同一把锁。
**跨文件耦合**：`history.go` 依赖 `providers.go` 的 **9 个私有符号**（`providerResolver`、`normalizeProviderKind`、`findCodexPath`、`findDSHPath`、`zstdBinary`、`openObservedSQLite`、`agyTranscriptRecord`、`containsString`、`agyFullTranscript`）→ **两个文件必须同包**。
**小瑕疵**：`intString`:1036 / `int64String`:1040 定义在 P6（mcode 区）却被 P3/P4/P5 调用，位置与用途错配。

### 1.6 `internal/observer/history.go`（798 行，28 个声明 / 21 个函数，6 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| H1 accumulator + SessionHistory | 24–310 | 287 | `historyCandidate`:31 `historyWindow`:38 `historyAccumulator`:48 `SessionHistory`:94 `truncateHistoryContent`:181 `normalizeHistoryTimestamp`:193 `historySource`:212 `resolveHistorySource`:217 `findAgyHistoryTranscript`:241 `history`:284 |
| H2 shared line reader | 311–345 | 35 | `scanHistoryLines`:313 |
| H3 agy | 346–435 | 90 | `cleanAgyUserContent`:358 `parseAgyHistory`:379 |
| H4 codex | 436–611 | 176 | `parseCodexHistory`:475（**158 行**） |
| H5 dsh | 612–733 | 122 | `dshTextBlocks`:633 `parseDSHHistory`:657 |
| H6 mcode | 734–798 | 65 | `parseMCodeHistory`:736 |

**耦合**：H1 是唯一枢纽（被 H3–H6 反向依赖 20+ 处）；**H5（DSH）是唯一不走 `scanHistoryLines` 的 provider**（走 zstd 解压流，:658），因此 `maxHistoryScanBytes` 对它不生效。无自有锁，但 `resolveHistorySource`:218 持 `providerResolver.mu`。

### 1.7 `internal/api/server.go`（964 行，50 个声明 / 43 个函数，8 个区块）

| 区块 | 行号 | 行数 | 职责 |
|---|---|---|---|
| S1 types/options/bind | 30–114 | 85 | `ExternalSessionSyncer`:45 `SessionHistoryReader`:52 `EngineCatalogProvider`:58 `Options`:63 `ValidateBindAddr`:79 |
| S2 server + conn registry | 115–322 | 208 | `wsConn`:115 `Server`:126 `Listen`:155 `Serve`:204 `pollLoop`:231 `broadcast`:262 `addConn`:269 `kickDevice`:297 `closeAllConns`:309 |
| S3 routes/auth/helpers | 323–425 | 103 | `routes`:323 `authed`:354 `authenticate`:365 `writeProtocolError`:396 `writeJSON`:406 `readLimitedBody`:418 |
| S4a snapshot/events/messages | 426–510 | 85 | `handleSnapshot`:426 `handleEvents`:447 `handleMissionMessages`:470 `missionSessionRef`:490 |
| S4b telemetry/history | 511–617 | 107 | `handleMissionTelemetry`:511 `handleMissionSessionHistory`:567 |
| S4c sessions/projects/artifact/file/catalog | 618–771 | 154 | `handleWorkspaceSessions`:618 `handleDiscoveredProjects`:639 `handleArtifact`:664 `handleMissionFile`:685 `handleEngineCatalog`:718 `handleMissionAttachmentUpload`:734 `handleArtifactRaw`:759 |
| S5 quota/telemetry/commands | 772–875 | 104 | `handleQuotas`:772 `handleTelemetry`:780 `handleCommands`:844 |
| S6 sync/stop/apns/pair | 876–964 | 89 | `handleMissionSyncExternal`:876 `handleStop`:895 `handleDeviceAPNS`:927 `handlePairComplete`:946 |

**锁**：`connMu`:150（连接表）、`wakeMu`:153（唤醒 channel）、`wsConn.once`:118、`closeOnce`/`wg`。
**耦合**：`routes`:323 扇出到 18 个 handler；handler 全部回指 `writeProtocolError`（40 处）/ `writeJSON`（26 处）；S5/S6 直接调 `broadcast`:262。**`ws.go` 依赖 8 个私有符号**（`wsConn`/`addConn`/`removeConn`/`closeNow`/`wakeChan`/`parseAfter`/`writeProtocolError`/`Server`）→ 必须同包。

### 1.8 `internal/store/queries.go`（885 行，81 个声明 / 78 个函数，13 个区块）

| 区块 | 行号 | 行数 | 区块 | 行号 | 行数 |
|---|---|---|---|---|---|
| Q1 control_state | 10–50 | 41 | Q8 gates | 378–476 | 99 |
| Q2 missions | 51–100 | 50 | Q9 operations | 477–565 | 89 |
| Q3 ledger | 101–159 | 59 | Q10 events | 566–610 | 45 |
| Q4 runs | 160–211 | 52 | Q11 leases | 611–665 | 55 |
| Q5 sessions | 212–282 | 71 | Q12 workspace_bindings | 666–762 | 97 |
| Q6 messages | 283–325 | 43 | Q13 mission lifecycle | 763–885 | 123 |
| Q7 artifacts | 326–377 | 52 | | | |

**耦合**：**跨区块边仅 4 条**（Q13→Q5 `sessionCols`/`scanSession`；Q13→Q8 `ListPendingGatesByMission`/`SaveGate`）→ 13 个区块几乎完全正交，是 8 个文件里**最容易按表拆文件**的。
**无锁、无事务逻辑**（`Queries` 绑定单个短事务，事务边界在 `store.go:125` `BeginTx`）。
**被同包依赖的私有符号**：`sessionCols`/`scanSession`/`messageCols`/`scanMessage`/`scanner`（`store/sync.go`、`store/roles.go`）。
**冗余**：`GetWorkspace`:710、`ListWorkspaces`:759 是 `GetWorkspaceBinding`/`ListWorkspaceBindings` 的纯别名；3 个泛化 list helper（`listGates`:460、`listOperations`:530、`listLeases`:649）。

---

## 2. 「新增第 5 个 AI 引擎」全链路触点矩阵 + 跨包重复能力

### 2.0 事实基线（✅ 亲自核实）

- `internal/adapter/` 下**只有 4 个引擎适配文件**：`codex.go`、`agy.go`、`dsh.go`、`mcode.go`；**不存在 claude/cc 引擎**（全仓 `claude` 仅出现在测试夹具与额度样例里）。
- 规范名与别名：`codex`；`agy`←`antigravity`；`dsh`←`dsf`/`deepseek`/`deepseek-flash`（**仅部分位置识别**）；`mcode`←`m4`/`minimax`/`minimax-code`（**仅部分位置识别**）。
- `core`/`store` **无引擎白名单**：`core/roles.go:21` 仅正则 `^[a-z0-9._-]{1,32}$`，`gates.go:1459-1460` 同；`api` 层无引擎枚举。但 `archguard` 禁止 `core`/`store` 出现 `neon|astra|m4|dsf|codex|agy|minimax|magpie` token（`internal/archguard/archguard_test.go:110`）——**新引擎名一旦写进 core/store 就会让架构守卫测试失败**。

### 2.1 必须新增的引擎适配代码（8 类，🔎 已抽查）

| # | 能力 | 落点 | 需实现的接口（定义位置） |
|---|---|---|---|
| 1 | CLI 派发 | 新建 `internal/adapter/<engine>.go` | `Runner`（`adapter.go:100-104`：`ProviderKind`/`Capabilities`/`Run`）；输入 `DispatchSpec`:53、回调 `EventSink`:85、结果 `RunOutcome`:94；可复用 `childEnvironment`:136、`startManagedCommand`:257、`limitedWriter`:224、`truncateRunes`:342 |
| 2 | 模型目录 | `internal/adapter/catalog.go` | 新 `scan<Engine>` + 注册进 `scan()`:188-208 的硬编码 4 项切片；返回 `protocol.EngineCatalogEntry`（`protocol/workspace.go:15`） |
| 3 | 会话发现 | `internal/discovery/discovery.go` | 新 `discover<Engine>` + 加入 `Discover`:164-170 的 providers 切片；输出 `protocol.WorkspaceSessionRef`（`protocol/workspace.go:148`） |
| 4 | 项目发现 | 同上 | 新 `collect<Engine>Projects` + 加入 `DiscoverProjects`:316-321 |
| 5 | 观察快照 | `internal/observer/providers.go` | 新 `<engine>Snapshot` + `snapshot`:208-214 switch 加 case；路径加进 `ProviderPaths`:45 / `defaultProviderPaths`:104 |
| 6 | 会话历史 | `internal/observer/history.go` | 新 `parse<Engine>History` + `resolveHistorySource`:221-236 与 `history`:288-305 两处 switch |
| 7 | 遥测 | 新建 `internal/telemetry/<engine>.go` | `telemetry.Provider`（`provider.go:35`，单方法 `Snapshot`）；可选 `sessionSnapshotter`:42 |
| 8 | 额度 | 新建 `internal/quota/<engine>.go` | `quota.Provider`（`quota.go:15`，单方法 `Snapshot`） |

### 2.2 本不该改却被迫修改的公共编排（Go 20 处，✅ 关键处亲自核实）

| # | 文件:行号 | 符号 | 需改动 |
|---|---|---|---|
| 1 | `internal/adapter/manager.go:208-217` | `normalizeProviderKind` | 别名表只有 `dsf→dsh`、`m4→mcode`（**不认 `antigravity`/`deepseek`/`minimax`**） |
| 2 | `internal/adapter/manager.go:745-767` | `unsupportedEngineMessage` | 显示名 switch + 「尚未接入」提示，两个 switch 都要加 |
| 3 | `internal/adapter/manager.go:126-132` | `ManagerOptions.AgyProxyURL` | 引擎专属配置写死在编排层 |
| 4 | `internal/adapter/catalog.go:188-208` | `CatalogProvider.scan` | 硬编码 4 项 `engines` 切片（dsh 是内联空实现，非独立函数） |
| 5 | `internal/adapter/catalog.go:30-40,90-101` | `CatalogOptions`/`catalogOptions` | 路径/配置字段与默认值 |
| 6 | `internal/adapter/catalog.go:378-470` | `cachedAgyModels`/`ResolveAgyModelVariant` | agy 专属 model+effort 变体钩子写死在 CatalogProvider |
| 7 | `cmd/pigeond/main.go:167-183` | serve flags | 新增 bin/路径 flag（现 4 个 `--*-bin` + 5 个路径 flag） |
| 8 | `cmd/pigeond/main.go:589-601` | `buildQuotaEntriesFromRoles` switch | 硬编码 `agy`/`codex`/`dsf,dsh,deepseek`/`m4,mcode,minimax` |
| 9 | `cmd/pigeond/main.go:630-644` | `buildTelemetryEntriesFromRoles` switch | 硬编码 `agy`/`codex`/`dsf,dsh`/`m4,mcode`——**缺 `deepseek`/`minimax`/`antigravity`，与上一行不一致** |
| 10 | `cmd/pigeond/main.go:538-562` | `defaultRoleSeeds` | 种子用旧别名 `dsf`/`m4` |
| 11 | `internal/discovery/discovery.go:164-170` | `Discover` providers 切片 | 硬编码 4 个发现函数 |
| 12 | `internal/discovery/discovery.go:316-321` | `DiscoverProjects` | 硬编码 5 次 collector 调用 |
| 13 | `internal/discovery/discovery.go:52-64,121-133` | `Options`/`defaultPath` | 路径覆盖字段 + 各 `discover*` 内散落的默认根路径 |
| 14 | `internal/discovery/discovery.go:1029-1042,1968,2124` | `workspaceMatcher.hint` / 项目名 rank | `hint("mcode","m4")`、`hint("agy")` 别名键与项目名优先级 |
| 15 | `internal/observer/providers.go:164-177` | `normalizeProviderKind` | 4 引擎别名表，未知返回 `""`（丢弃） |
| 16 | `internal/observer/providers.go:194-221` | `providerResolver.snapshot` | 按规范名 switch 到 4 个读取器 |
| 17 | `internal/observer/providers.go:47-56,104-122` | `ProviderPaths`/`defaultProviderPaths` | 4 引擎默认库/目录写死 |
| 18 | `internal/observer/history.go:217-239,284-307` | `resolveHistorySource`/`history` | 两处 switch |
| 19 | `internal/telemetry/provider.go:46-58` | `canonicalTelemetryProvider` | 别名表（`dsf→dsh`/`m4→mcode`/`antigravity→agy`），影响 `SnapshotForSession`:78,89 的条目匹配 |
| 20 | `internal/api/server.go:488-503` | `missionSessionRef` | 硬编码去 `.jsonl`/`.zstd`/`session-` 并截 12 rune——新引擎原生 ref 形式不同会被截坏 ⚠️ |

### 2.3 Apple 端被迫修改点（9 处，🔎 已抽查）

| # | 文件:行号 | 符号 | 需改动 |
|---|---|---|---|
| 1 | `State/ComposerRouting.swift:51-61,188-190` | `isExecutionEngineReady` | 执行就绪白名单（`codex/agy/antigravity/dsh/dsf/mcode/m4`），不加则新引擎角色在输入区被禁用 |
| 2 | `State/HumanPresentation.swift:262-277` | `quotaProviderDisplayName` | 展示名 switch（唯一含 `deepseek-flash`/`minimax-code` 的表） |
| 3 | `State/PigeonStore.swift:1789-1802` | `engineCatalogEntry(for:)` | catalog key 别名映射（`deepseek→dsh`、`minimax→mcode`、`antigravity→agy`） |
| 4 | `Models/PigeonModels.swift:790-798` | `providerLabel` | 4 个规范名 switch |
| 5 | `Models/PigeonModels.swift:441-452`（:446）；`UI/MissionChatView.swift:921` | effort 可用性 | `provider == "agy"` 特判（**同一规则在两个文件重复**） |
| 6 | `UI/BindSessionSheet.swift:3-9,19-26` | `canonicalBindEngine`/`bindEngineToolName` | 别名表 + 工具名 switch |
| 7 | `UI/RoleManagementView.swift:11-16,19-31` | `roleEngineOptions`/`roleEngineLabel`/`known` | 硬编码选项 `agy/codex/dsf/m4` 与已知别名集合 |
| 8 | `UI/WorkspaceBindingView.swift:213,373,801-808,878-882` | `providerHints["agy"]` | agy 专属项目 hint 表单 |
| 9 | `internal/archguard/archguard_test.go:103-147,1016-1113` | `forbiddenNames` / `main.go` 必需字符串检查 | 策略层：是否把新引擎名纳入禁用集合/接线检查（代码不会自动强制）⚠️ |

**别名集合不一致（✅ 亲自核实）**：`main.go` 额度分支认 `deepseek/minimax`，遥测分支不认；observer 认 `antigravity/minimax`，`adapter/manager.go` 不认；Apple `HumanPresentation` 认 `deepseek-flash/minimax-code`，Go 侧全都不认。

### 2.4 跨包重复实现的底层机制（🔎 关键项已核实）

**B1 只读 SQLite（`mode=ro&immutable=1`）— 2 份逐行同构**
- `internal/discovery/discovery.go:46`（`readOnlySQLiteSuffix`）+ `openImmutableSQLite`:1744（URL 拼装 + `SetMaxOpenConns(1)`）；调用点 :439,523,756,1932,2094
- `internal/observer/providers.go:24`（`observedSQLiteSuffix`）+ `openObservedSQLite`:328；调用点 `providers.go:383,951`、`history.go:248,741`
- 两者均**无 busy_timeout / 每查询超时**；`archguard_test.go:1076` 甚至硬断言 discovery 源码必须含该字面量。

**B2 zstd 寻路与解压 — 4 份**
| 副本 | 位置 | 差异 |
|---|---|---|
| discovery | `lookPathZstd`:1568 / `readDSHTitle`:1586 | archguard 禁 `os/exec`，手写扫 `PATH`；`os.StartProcess`+`os.Pipe`；只读前 32KiB/30 行 |
| observer 快照 | `zstdBinary`:846 / `parseDSHSnapshot`:871 | 覆盖路径→`exec.LookPath`→固定 `/opt/homebrew` 等三档；结果缓存进 resolver（持 `r.mu`）；无字节上限 |
| observer 历史 | `parseDSHHistory`:657 | 复用 `zstdBinary()`，但解压与读取另写一份 |
| telemetry | `telemetry/dsh.go:51,78,172` | `command`/`lookPath` 可注入；`WaitDelay=2s`；`scanJSONLines` 限 64MiB |

**B3 JSONL 正/逆向扫描 — 9 份**
`discovery.go` 4 份（`readCodexFirstLine`:1281 / `readCodexSessionIndex`:1323 / `readCodexTitle`:1374 / `extractDSHTitle`:1630）、`observer/providers.go` 2 份（`scanLinesReverse`:230 逆向 256KiB 块 / `lineNumberAtOffset`:297）、`observer/history.go` 1 份（`scanHistoryLines`:313）、`telemetry/provider.go` 1 份（`scanJSONLines`:259）、`quota/codex.go` 1 份（尾部逆扫 1MiB 块）。缓冲大小（64KiB/256KiB/1MiB）、字节上限（1MiB/4MiB/8MiB/16MiB/32MiB/64MiB）、是否检查 `ctx` 各不相同。

**B4 引擎别名归一化 — Go 5 份 + Swift 6 份**（见 2.2/2.3；`main.go` 额度与遥测两份还不一致）

**B5 截断与限额 — 至少 7 种截断语义**
`adapter/adapter.go:342`（rune+`…`）、`adapter/manager.go:1069`（UTF-8 字节，无省略号）、`core/gates.go:1360` `truncatedUTF8`、`core/gates.go:1371` `redactedSessionRef`、`core/hub.go:251` `truncatePushPreviewSource`（512 rune）、`observer/history.go:181` `truncateHistoryContent`（16KiB + truncated 标志）、`apns/client.go:328` `truncatePushPreviewRunes`（80 rune，回退空白边界）。限额常量散落 10 个文件（`discovery.go:32-45` 13 个、`observer/providers.go:23-30` 6 个、`quota/codex.go:21-26`、`telemetry/provider.go:26-30` 等）。

**B6 TCC / 路径判断 — TCC 唯一副本，路径展开 5 份**
- TCC：`discovery.go:94` `isTCCProtectedPath` + `tccPolicy`:243-303，**全仓唯一实现**（纯词法，不触碰文件系统）。
- 家目录展开：`quota/deepseek.go:293` `expandHomePath`（唯一支持 `~`）、`telemetry/provider.go:222` `defaultHomePath`、`discovery.go:79/121` `homeDir`/`defaultPath`、`observer/providers.go:104`、`adapter/catalog.go:115,123` + `adapter/mcode.go:39` + `adapter/agy.go:359,404`。
- 同一引擎路径字面量跨包重复：`~/.codex/sessions` 4 处、`~/.dsh/sessions` 3 处、`~/.minimax/v2/sqlite/runtime-state.sqlite` 2 处、`~/.gemini/antigravity*/brain` 3 处、`~/.minimax/config.yaml` 3 处。

**B7 其他成对重复（✅ 亲自扫描 1418 个函数得出）**
| 机制 | 副本 A | 副本 B | 说明 |
|---|---|---|---|
| Aggregator（缓存/刷新/Reconfigure） | `quota/aggregator.go` | `telemetry/aggregator.go` | **9 个同名方法**（`NewAggregator`/`initialCacheEntry`/`Reconfigure`/`Start`/`Refresh`/`refreshAll`/`refreshOne`/`apply`/`Snapshot`），结构镜像；差异仅超时（15s vs 10s/15s）与 `SnapshotForSession`/`applyHealth` |
| `walkCandidates` | `discovery.go:1213` | `telemetry/provider.go:196` | 逻辑同构（WalkDir + mtime 倒序），各自定义 `candidateFile` |
| `isUUID` | `discovery.go:1095` | `telemetry/provider.go:470` | 各一份 |
| 短会话引用 | `discovery.go:1114` `shortSessionRef` | `telemetry/provider.go:447` `shortUUIDRef`；`api/server.go:490` `missionSessionRef`；`core/gates.go:1371` `redactedSessionRef` | 4 套截短规则 |
| 未集成占位 Provider | `quota/quota.go:21` | `telemetry/provider.go:140` | 都实现 `unconfigured()` |
| NO_PROXY 基线 | `adapter/adapter.go:24` | `quota/agy.go:17`、`cmd/pigeond/main.go:36` | **3 份相同字面量** |
| 子进程环境隔离 | `adapter/adapter.go:136` `childEnvironment` | `quota/agy.go:67` `agyChildEnv`+`mergeNoProxy` | 语义不同（quota 版不过滤小写代理键） |
| JSON 字段提取 | `adapter/adapter.go:353-381` | `telemetry/provider.go:281-351` | 精确 key vs 规范化 key |
| 时间解析 | `discovery.go:1789-1855` | `telemetry/provider.go:400-445`、`observer/history.go:193-214`、`quota/{agy,codex,minimax}.go` | 无 `protocol` 公共时间工具 |
| 原子写临时文件 | `core/artifact.go:158,271`（两处） | `core/gates.go:2407` `writeImmutableArtifact`；`adapter/dsh.go:116` | artifact 版带目录 Sync + 哈希校验，gates 版无 |

---

## 3. Apple 端（`PigeonKit`）状态扇出与巨石视图切片

### 3.1 `PigeonStore.swift`：44 个 `@Published` 全部集中在 44–87 行（✅ 亲自核实）

`PigeonStore` 是**单一** `ObservableObject`（`PigeonStore.swift:43`），因此**任一 `@Published` 写入都会让所有已挂载的 `@ObservedObject` 视图 body 失效**（证据：全部视图均 `@ObservedObject var store`，如 `MissionChatView.swift:101/2123/2636`、`PigeonRootView.swift:14/122/432`、`QuotaView.swift:7` 等 20+ 处）。

| 业务域 | `@Published`（行号） | UI 读取点（文件 × 代表行号） |
|---|---|---|
| 连接/同步 | `state`:44 `connectionState`:45 `lastSyncedAt`:46 `pairedDevice`:47 `serverURL`:48 `notificationPermission`:83 | `connectionState` 跨 **8 个文件**（MissionChat×9、Pairing×5、Root×2、Components、RoleManagement:37、QuotaView:62、MissionListView:69、WorkspaceBinding:169）；`lastSyncedAt` 直接仅 `PigeonRootView:473`，间接经 `connectionLabel`/`offlineSummary` 到 Pairing/MissionChat/MissionList；`state` 经派生属性被**所有页面**读取 |
| 消息/议题 | `lastErrorMessage`:62 `lastCommandErrorMessage`:63 `pendingDecisionGateIDs`:70 `isPostingMessage`:71 `isCreatingMission`:72 `isArchivingMission`:73 `isDeletingMission`:74 `isRenamingMission`:75 `isStopping`:76 `isRearming`:77 `isDispatchingTask`:80 `isBindingSession`:81 `isSyncingExternalSessions`:82 `loadedMessageMissionIDs`:87 | `pendingDecisionGateIDs`→GateCard/DispatchSheet/HandoffCard；`lastCommandErrorMessage`→5 个文件；`isCreatingMission` **UI 零读取**；`isArchiving/Deleting/Renaming` 经 `isMutatingMission`:168 被 MissionChat 读；`loadedMessageMissionIDs` 经 `hasLoadedMessages(for:)`:175 |
| 角色/工作区 | `isMutatingRole`:78 `isMutatingWorkspace`:79 `workspaceSessionsByKey`:54 `workspaceSessionsLoadingKey`:55 `workspaceSessionsError`:56 `engineCatalog`:68 `engineCatalogError`:69 | `isMutatingWorkspace` 跨 3 文件；`engineCatalog` 经 `engineCatalogEntry(for:)`:1789；`engineCatalogError` **UI 零读取** |
| 额度/遥测 | `quotas`:49 `quotaError`:50 `telemetry`:51 `telemetryError`:52 `missionTelemetryByMission`:53 `workspaceTelemetryByKey`:60 `workspaceTelemetryError`:61 | `quotas`→QuotaView/Root；`missionTelemetryByMission` 仅 MissionChat；**`telemetry`/`telemetryError`/`workspaceTelemetryByKey`/`workspaceTelemetryError` UI 零读取**（✅ 我 grep `store.<属性>` 于 `UI/` 目录，零命中） |
| 发现/附件 | `discoveredProjects`:57 `discoveredProjectsLoading`:58 `discoveredProjectsError`:59 `lastArtifactError`:64 `lastWorkspaceFileError`:65 `sessionHistoryError`:66 `artifactPreviews`:67 | `discoveredProjects*`→WorkspaceBinding/MissionList；三个错误字段各 1 个 sheet；`artifactPreviews` **UI 零直接读取** |
| 偏好/导航 | `pendingNavigationMissionID`:84 `appearancePreference`:85 `missionRolePreferences`:86 | `pendingNavigationMissionID`→Root×7；`appearancePreference`→Root×3 + Pairing；`missionRolePreferences` 经 `missionRolePreference`:286 |

**高频变化与重绘风险（✅ 事实 + ⚠️ 推断）**：
1. **心跳路径放大（事实）**：`consumeWebSocket` 每帧先 `PigeonReducer.apply(frame:to:&state)`（`PigeonStore.swift:1021`），随后 `.events`/`.heartbeat` 分支各写 `connectionState = .online` 与 `lastSyncedAt = Date()`（:1033-1037）→ **每帧至少 3 次 `@Published` 写**。
2. **零消费者属性（事实，7 个）**：`telemetry`、`telemetryError`、`workspaceTelemetryByKey`、`workspaceTelemetryError`、`artifactPreviews`、`engineCatalogError`、`isCreatingMission`——发布开销存在但无 UI 消费者。
3. **消息加载计数不发布（事实）**：`messageLoadCounts`:111 是 `private` 非 `@Published`，`beginMessageLoad`/`endMessageLoad`:931-942 只改它；`isLoadingMessages(for:)`:179 在 UI 无调用 → ⚠️ 推断加载态不会自行驱动重绘。
4. **Store 更新入口（事实）**：只有「服务端权威投影」走 `PigeonReducer` 收敛到单一 `state`（`PigeonReducer.apply` 系列，Store 侧调用点 818/853/907/958/1017/1021/1112/1146/1180/1225/1257/1309/1330/1360/1421/1458/1511/1541/1656/1735）；其余约 40 个 `@Published` 全部由 Store 方法**直接赋值**，且 `pair`:446-473、`unpairLocal`:488-527、`handleUnauthorized`:1046-1085 一次操作连发多次发布，无批处理。
5. ⚠️ **重绘粒度未实测**：SwiftUI 对 `objectWillChange` 的实际 body 重算范围（含 `TabView` 隐藏页是否保持挂载）需设备实测。

### 3.2 巨石视图 / 模型切片（🔎 已抽查关键行）

**`MissionChatView.swift`（2842 行）**
| 区块 | 行号 | 说明 |
|---|---|---|
| 滚动计划（纯类型） | 40–98 | `MissionChatScrollTrigger`/`Plan`/`Planner`:52/`Tracker`:79/`TargetBox`:96 |
| `MissionChatView` 主体 | 100–2014 | 属性 100–133；派生 141–177（含 `missionTelemetryRefreshKey`:168，**拼接 `store.state.highWater`**，挂 `.task(id:)`:357 → ⚠️ 每个事件都可能触发遥测网络刷新）；`body`:179–417；状态栏/横幅 464–732；消息区与滚动 736–849；Composer 派生 853–894；模型/推理选项 896–958；输入状态 960–1174；菜单 1176–1407；图片输入 1409–1537；胶囊 1539–1794；动作 1796–2013（`sendComposer`:1920） |
| 纯类型 | 2016–2120 | `HandoffQuickForward`:2016 `ReportDoneArtifacts`:2048 `MessageStreamProjection`:2063（`visibleMessages`:2064 过滤+淘汰） |
| `MessageRow` | 2122–2631 | **每行独立 `@ObservedObject store`:2123**；`author`:2134 每行全量 `sessions.filter`；`maxContentWidth`:2169 三个魔法阈值；`quickForwardRoles`:2440 每行 filter+sort |
| `MissionSessionContextPopover` | 2635–2842 | 又一个 `@ObservedObject store`:2636 |

**埋在 View 未抽出的纯逻辑**：`MissionChatScrollPlanner.plan`:53、`messages`→`visibleMessages`:2064、`enabledRoles`:858、`HandoffQuickForward.eligibleRoles`:2019、`ReportDoneArtifacts.normalizedIDs`:2049、`composerPrompt`:1029（5 种中文提示拼接）、`missionSessionCapsuleText`:695、`sessionStateLabel`:716、`shortPermissionLabel`:1796、`plainText`:2600；**重复实现**：`telemetryHealthColor`:725 与 `healthColor`:2834 逻辑相同；`effortOptions` 的 agy 特判:919 与 `PigeonModels.swift:446` 重复；布局常量散落（`avatarSize=26`:2131、附件网格 82/260:2573、弹层宽 300/330/380:2732）。

**`PigeonModels.swift`（1813 行）**：15 处手写 `init(from:)` + 41 处 `CodingKeys`；`DeviceCommand`:1263-1396（36 个存储属性 + 逐字段手写 init:1301-1359）是样板最集中处；**容错策略不统一**——`PigeonSnapshot`:30/`RoleProfile`:137/`WorkspaceBinding`:333/`GateSnapshot`:987 保留必填字段，而 `WorkspaceSessionRef`:564/`SessionHistoryItem`:643/`DiscoveredProject`:777/`SessionTelemetry`:1623 把所有字段降级为可选+默认（Go 端对应字段多为非 `omitempty` 必填）→ ⚠️ 推断协议字段缺失会被静默吞掉。

**`MarkdownMessageView.swift`（1469 行）**
| 区块 | 行号 | 说明 |
|---|---|---|
| 链接/块模型 | 7–219 | `WorkspaceFileLinkParser`:21 `MarkdownBlock`:97（**无 image case**）`MarkdownCodeForwarding`:112 `maxMarkdownNestingDepth=2`:142 |
| `MarkdownDocument` 解析器 | 232–810 | `parse`:239（**NSCache，countLimit 128 / totalCostLimit 2MB**，key=全文）`parseUncached`:260 `parseHeading`:358 `parseFenceOpen`:406 `parseList`:592 `parseTable`:781 |
| 行内格式化 | 812–837 | `MarkdownInlineFormatter.attributedString`:813 —— **无缓存**，`MarkdownInlineText.body`:898 与 `MarkdownTableCell.body`:1202 每次渲染重算 |
| 渲染视图 | 839–1469 | `MarkdownMessageView`:839（**init:857 调 parse**）`MarkdownCodeBlockView`:981 `MarkdownTableView`:1154 `MarkdownQuoteView`:1231 `MarkdownListItemView`:1300 `MarkdownDispatchProposalView`:1382 |

**问题点**：解析器（纯逻辑，232–837）位于 `UI/` 目录；列表 marker 两套实现（`MarkdownListItem.marker`:92 vs `MarkdownListItemView.markerText`:1310）；围栏解析两套（:284 vs :660；`parseFenceOpen`:406 vs `parseFenceOpenIgnoringIndent`:583）；**无语法高亮**；引用嵌套递归调 `parseUncached`:316 不走缓存且**不受 `maxMarkdownNestingDepth` 约束**。

**3 个千行级设置页**
| 文件 | 内部区块 | 埋在 View 的纯逻辑 |
|---|---|---|
| `PairingConnectionView.swift`（1015 行） | 主视图 9–971（配对表单 224–305、已配对区 274–406、本地配对卡 445–581、设备列表 582–759）+ `CollapsibleCardSection`:973 | `platformLabel`:419 / `localPlatformLabel`:934（**两份平台映射**）、`activeLocalDevices`:733 / `revokedLocalDevices`:749 排序过滤、`parseLocalDeviceDate`:952（ISO8601 双格式回退）、`formatLocalDeviceTime`:942、`startCountdown`:803 倒计时状态机 |
| `RoleManagementView.swift`（1003 行） | 5 个自由函数 19–72 + 列表页 87–221 + 卡片 223–328 + `RoleAutoSaveQueue`:344 + 编辑弹窗 413–1003 | `roleSlotIsValid`:49、`roleOptionIsSafe`:53、`roleEngineLabel`:19、`roleColorName`:61、`roleWriteBlockedNotice`:33、`moveRole`:194（重排算法与网络写回混杂）、`validationError`:870、`makeSlot`:477 |
| `WorkspaceBindingView.swift`（992 行） | 列表页 16–267 + `WorkspaceAutoSaveQueue`:278 + 编辑弹窗 335–992 | `workspaceValidationMessage`:897、`appendExtraPaths`:831（去重合并）、`parsedExtraPaths`:870、`currentProviderHints`:876、`clearDiscoverySelectionIfEdited`:812/821、`applyDiscoveredProject`:796 |

---

## 4. 测试套件结构与隔离度测绘

### 4.1 Go 侧（13 个有测试的包，30 个含测试的文件 + 2 个纯 helper，280 个 `func Test`）✅ 计数亲自核实

**全局事实**：**零 `TestMain`、零 `t.Parallel()`、零 `testing.Short()`、零 build tag**（✅ 我 grep 全 `internal/**/*_test.go` 无命中）→ 全量 `-race` 串行跑，无短模式可跳过重型用例。

**共享 fixture 及其环境规模（🔎 已核实定义行）**
| Helper | 位置 | 搭建的环境 |
|---|---|---|
| `openTestStore` | `store/store_test.go:13` | 临时 SQLite |
| `newTestEnv` | `core/helpers_test.go:33` | 临时 SQLite + **完整 `core.Hub`** + staging/objects + 默认 mission/run/attach（无 HTTP/WS） |
| `newAPIEnv` | `api/helpers_test.go:43` | 临时 SQLite + 完整 Hub + **真实本地 HTTP/WS 服务** + 配对两设备 |
| `newUDSFixture` | `uds/uds_test.go:34` | 临时 SQLite + 完整 Hub + **真实 Unix socket 服务** |
| `newObserverTestEnv` | `observer/observer_test.go:37` | 临时 SQLite + 完整 Hub + 种子 role/workspace/session + push hook |
| `newFakeHub`/`newLeaseAwareHub` | `adapter/adapter_test.go:1937,2065` | **纯内存** Hub 接口替身（不起 Store/HTTP） |
| `buildWave2Binary`/`buildPigeond` | `api/e2e_test.go:57`、`mcp/e2e_test.go:61` | **真实 `go build`** 产出 `pigeond` |

**逐文件隔离度（按等级归组）**
| 等级 | 文件（测试数） | 关键依赖证据 |
|---|---|---|
| L0 纯单测 | `protocol/protocol_test.go`(8) | 无 I/O / 子进程 / 网络 |
| L1 临时文件/SQLite+Hub | `core/*` 全部 13 个文件（68 个测试，最大 `core_test.go` 2414 行/22）、`store/store_test.go`(7)、`store/wave2_test.go`(1)、`adapter/wave5o_test.go`(6)、`discovery/wave5o_test.go`(3) | 全部经 `newTestEnv`；`core/lease_control_test.go:292` 同库起第二个 Hub |
| L1+L3（真实子进程） | `adapter/adapter_test.go`(46，3239 行)、`adapter/catalog_test.go`(5)、`observer/observer_test.go`(11)、`observer/history_test.go`(5)、`telemetry/telemetry_test.go`(20) | `writeExecutable`:19 生成**可执行假 CLI** 并由生产 runner 真正启动（20+ 处）；假 zstd shell 脚本（`telemetry_test.go:409`、`observer_test.go:454`、`history_test.go:207`） |
| L2（真实网络/socket） | `api/api_test.go`(28，3167 行)、`api/helpers_test.go`、`uds/uds_test.go`(5)、`quota/quota_test.go`(25)、`apns/client_test.go`(12) | `newAPIEnv` 真实 HTTP/WS；`quota_test.go` 11 处 `httptest.NewServer`；`apns/client_test.go:137` 真实 HTTP/2 TLS server |
| L3+L4（工具链 + 真实环境） | `api/e2e_test.go`(2)、`mcp/e2e_test.go`(2)、`archguard/archguard_test.go`(13)、`discovery/discovery_test.go`(13) | `go build` + 真实 `pigeond serve/mcp/admin`；`archguard` 跑 `go list`/`git ls-files`（:305,937,683）并读 `os.UserHomeDir`(:702)；`discovery_test.go:65` 依赖系统 `zstd`，缺失时 `t.Skip`:67 |
| 条件跳过（仅 3 处） | `telemetry_test.go:412`（POSIX shell）、`telemetry_test.go:604`（真实本机遥测 smoke，需显式环境变量）、`discovery_test.go:67`（缺 zstd） | 其余全部无条件执行 |

### 4.2 Swift 侧（12 个测试文件 + 2 个 helper，194 个 `func test`）✅ 计数亲自核实

| 等级 | 文件（测试数） | 证据 |
|---|---|---|
| S0 纯单测 | `MarkdownMessageTests`(26)、`PigeonReducerTests`(16)、`HumanPresentationTests`(13)、`ProtocolContractTests`(12)、`MissionChatScrollTests`(6) | 仅 `Fixtures` JSON / 纯模型断言 |
| S1 内存 fake | `WorkspaceDispatchTests`(39，2708 行)、`PigeonStoreTests`(35，1712 行)、`TelemetryTests`(17) | `FakeHTTPTransport`/`FakeWSStreaming`（`TestSupport.swift:124,235`）；`PigeonStoreTests` 另用临时 `UserDefaults(suiteName:)`:1649；Keychain 仅验证 query 构造 |
| S2 临时 FS + 假 CLI | `LocalPairingAdminTests`(17) | 临时目录 + 可执行假 `pigeond`/`tailscale` shell 脚本 |
| S3 真实网络栈 | `NetworkResilienceTests`(11，938 行) | `URLProtocol` 桩 + **真实 `NWListener` TCP/WS 测试服务器**:610；多处 wall-clock 断言（⚠️ flaky 风险） |
| S4 真实子进程全栈 | `PigeonIntegrationTests`(1)、`TelemetryIntegrationTests`(1) | 经 `IntegrationHarness`：`go build`(:96) → 启动真实 `pigeond serve`(:160) → 轮询端口/健康(:169,202) → 真实 admin UDS(:223) + MCP stdio(:261)；后者另需 `/usr/bin/env zstd` |

**耦合规模**：`IntegrationHarness.swift`（413 行）耦合「Go 工具链 + 二进制构建 + daemon + HTTP/WS + UDS + MCP + SQLite + 文件系统」，仅被 2 个 E2E 文件使用；`TestSupport.swift`（261 行）是纯内存 fake，被 4 个测试文件复用（`PigeonStoreTests` 57 处、`WorkspaceDispatchTests` 23 处）。

### 4.3 难以做针对性单元测试的核心逻辑（🔎 已核实）

| 生产逻辑 | 为何难以孤立 | 现有覆盖 |
|---|---|---|
| `Hub.dispatchCommand`(`gates.go:1410`)、`decideCommand`(:1760)、`consumeHandoffDispatch`(:1103) | 单事务内跨 gate/run/session/operation/control 读写 + 提交后触发 hook | `core_test.go:1084,1320,1497,1594,1728`（`newTestEnv` 集成式）；HTTP 层 `api_test.go:2659` |
| `ProposeHandoffDispatch`(:737)、`ProposeElevatedRetryGate`(:871)、`insertHandoffGateTx`(:604)、`ensureHandoffRunBudgetTx`(:668) | 需 mission/run/session/role/binding + 预算计算 + 事件广播 | `core_test.go:1320,1497,1594,2245`；`lease_control_test.go:340` |
| `BeginExecution`(:1935)、`ReportExecutionProgress`(:2130)、`ReportExecutionDone`(:2225)、租约(:2114) | 跨表事务 + lease fence + session generation + 不可变对象写入 | `core_test.go:1835,1896`；`lease_control_test.go:25,83,340` |
| **`SetExecutionSessionNativeRef`(:2043)、`FinishExecution`(:2086)、`ReportExecutionFailed`(:2269)** | 同上 | **✅ 我 grep 全 `internal/`：只有 `adapter_test.go:1950,1956,1998`（fakeHub）与 `:2095,2102,2164`（leaseAwareHub）的替身实现，没有任何测试调用真实 `*core.Hub` 的这三个方法** → 显式断言缺口 |
| `Hub.Call`(`hub.go:437`)、`preAuth`(:580)、`bindRequestTx`(:624)、`PushEventMetadata*`(:214,223) | token registry + envelope 绑定 + operation/session/run 校验 + push hook | `ask_gate_test.go:98,165,223,273,300`；`push_meta_test.go:67,154,288` |
| `Scanner.Discover`(:141)、`DiscoverProjects`(:307)、`isTCCProtectedPath`(:94)、`lookPathZstd`(:1568) | 真实文件系统 + 临时 SQLite/JSONL + 4 provider 容错 + 外部 zstd + 默认走 `os.UserHomeDir`(:83) | `discovery_test.go` 12 处 + `wave5o_test.go` 3 处；HTTP 层 `api_test.go:2527,2616` |
| `Manager.HandleDispatch`(`manager.go:352`)、`execute`(:427)、`runSink`(:808)、`renewLease`(:770) | Hub 接口 + Runner + lease 心跳 + 进程事件 + artifact + drain/cancel 并发 | fake Hub/Runner：`adapter_test.go:1766,2216,2308,2516,2574,2609,2662,2686,2963,3167`；**无「真实 Hub + 真实 Manager + 真实 Runner」串联测试** |
| `api.Listen`(:155)、`routes`(:323)、`authed`(:354)、`pollLoop`(:231)、18 个 handler | 真实 device token 鉴权 + WS hijack + Hub poll loop | `api_test.go` 全量（`newAPIEnv`）；`api/e2e_test.go:177-600` 真实二进制双设备闭环 |

---

## 5. 亲自核实 vs 推断/待验证

**我本人直接核实（✅）**：基线与工作区状态；8 个 Go 文件的行数、符号骨架、区块边界、区块间引用边、共享私有符号、锁与事务 helper 使用点、同包跨文件符号依赖；44 个 `@Published` 的行号与 7 个零消费者属性；WS 心跳 3 次发布；`MarkdownDocument` 的 NSCache 参数与 init 调用点；`missionTelemetryRefreshKey` 含 `highWater` 且挂 `.task(id:)`；引擎 case 字面量与 4 处归一化函数；`main.go` 额度/遥测别名集不一致；只读 SQLite DSN 两份、zstd 四份、跨包同名函数重复（1418 个函数扫描）；Go 280 / Swift 194 测试计数；零 `t.Parallel`/`testing.Short`/`TestMain`/build tag；三个 Hub 执行方法无真实测试调用；quota/telemetry Aggregator 9 个同名方法。

**子任务产出、我已抽查关键行（🔎）**：42 项引擎触点矩阵的绝大多数行号；跨包重复清单的细节差异；Swift 三文件与三个设置页的区块行号；Go/Swift 逐文件隔离度与 fixture 规模。

**推断/待验证（⚠️）**：
1. SwiftUI 实际重绘范围（`TabView` 隐藏页是否保持挂载、body 重算耗时）——需设备实测。
2. `missionTelemetryRefreshKey` 因 `highWater` 导致的遥测刷新频率——未实测请求次数。
3. Markdown NSCache 实际命中率（取决于 SwiftUI 是否重建 View 值）。
4. `api/server.go:490` `missionSessionRef` 对新引擎原生 ref 的截断兼容性。
5. Go/Swift 多个基于 wall-clock 的断言在高负载下的抖动（`quota_test.go`、`api/e2e_test.go`、`NetworkResilienceTests`）。
6. 新增引擎后现有「恰好 4 项」类测试断言是否失败——需运行测试（本次只读未运行）。
7. `PigeonModels` 中 6 个 DTO（`ControlView`/`StopResponse`/`PostMessageResult` 等）的 Go 源结构未逐一定位；`GateSnapshot` 的 7 个卡片投影字段来源未追到 `GateView`。

---

## 6. 交付说明

本次为**严格只读**测绘：未创建、修改或删除任何文件，未运行任何构建/测试命令，因此没有可交付的文件产物——完整测绘结果即本回复正文。若需要落盘成文档（如 `docs/architecture-map.md`），请在解除只读模式后告知。