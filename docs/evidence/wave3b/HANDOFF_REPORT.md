# Pigeon · Wave 3b + 真机联调 / 阶段 A / 阶段 B / 归档删除 · 脱敏阶段验收回执

> 日期：2026-12-27（Asia/Shanghai）
> 基线：`develop @ 53f4776` + 本轮开始时已有的群归档/删除未提交改动
> 范围：Wave 3b APNs 锁屏脱敏推送、近期真机联调、阶段 A 人类友好化、阶段 B 动态角色、
> 群归档/解散删除，以及本轮「表单 prompt + 活文档」收口。
> 本回执只保留可复核的脱敏摘要：没有本机绝对路径、真实姓名、邮箱、Team ID、APNs Key ID、
> 私人 Bundle ID、UDID、硬件型号代码、具体金额或设备 token。

## 1. 交付范围一览

| 阶段 | 已落地内容 | 主要落点 |
|---|---|---|
| **Wave 3b** | Go 标准库 APNs：ES256 provider JWT（45 分钟缓存）、HTTP/2、64 容量队列、10 秒超时、410/400 自动清 token；四类脱敏载荷；`POST /v0/devices/apns`；双端通知权限、token 上传、点击直达群聊 | `internal/apns/`、`internal/api/`、`internal/core/`、`cmd/pigeond/main.go`、`apple/PigeonApp/Shared/PigeonAPNsBridge.swift`、`PigeonStore.swift`、`PigeonRootView.swift`、两份 platform entitlements |
| **真机联调准备** | Tailscale Serve 仅 tailnet、不启用 funnel；本地回环/HTTPS 未带 Bearer 返回 401；`pigeond mcp` 真机 stdio 握手与 `report / artifact / ask_human` 冒烟；`agy usage` 超时修复为 15 秒并验证 4 个窗口；schema v3 迁移与数据保全 | 本机只读复核记录、`internal/quota/aggregator.go`、`internal/quota/agy.go`、`cmd/pigeond/main.go` |
| **阶段 A** | `HumanPresentation` 纯函数层（时间/角色/额度窗口/文案）；弹性偏置气泡；新建群表单重塑；人类友好文案、审批/产物/额度/配对页收口 | `apple/Packages/PigeonKit/Sources/PigeonKit/State/HumanPresentation.swift` 与 UI 文件 |
| **阶段 B** | schema v3 `role_profiles`；`upsert_role` / `delete_role`；4 个默认角色 + 事件同步 + 额度热重建；双端角色管理界面 | `internal/store/{schema.go,roles.go}`、`internal/core/roles.go`、`internal/quota/aggregator.go`、`RoleManagementView.swift`、`PigeonRootView.swift` |
| **群归档 / 删除** | `archive_mission` / `delete_mission` 两条事务性命令；归档只读留史；删除按外键级联、仅移除独占产物；双端菜单、确认、只读横幅、归档折叠组、删除后退出 | `internal/core/missions.go`、`internal/core/commands.go`、`internal/store/queries.go`、`MissionChatView.swift`、`MissionListView.swift`、`PigeonRootView.swift` 等（本轮开始前已有、未提交） |
| **本轮收口** | 新建群只用「群聊名称 / 所属项目」两个 `label + prompt:` 字段并移除「高级设置 / 协作模板」；角色编辑字段改为 `label + prompt:` 并删除静态提示行；新增 `README`、用户实战手册、权威现状、本回执，更新 MCP 模板 | 见 §2 的 7 个文件 |

## 2. 本轮直接改动（7 个白名单文件）

**UI（2）**

- `apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift`
  - `NewMissionSheet` 改为两个 `label + prompt:`：
    `TextField("群聊名称", text: $title, prompt: Text("例如：Pigeon 界面打磨"))`、
    `TextField("所属项目", text: $workspaceKey, prompt: Text("例如：Pigeon"))`；
  - 彻底移除 `DisclosureGroup("高级设置")` 与 `templateRef` 输入框、状态量；
    `store.createMission` 静默传默认 `"core/0.1"`；
  - 保留已有项目快捷胶囊，footer 说明「所属项目既是归类标签，也决定写冲突边界：同一项目
    同时只允许一个任务修改，不同项目可以并行」。
- `apple/Packages/PigeonKit/Sources/PigeonKit/UI/RoleManagementView.swift`
  - `TextField("角色名称", ..., prompt: Text("例如：架构评审、测试官"))`，删除下方静态提示行；
  - `TextField("职责说明", ..., prompt: Text("可选，简述这个角色负责什么"), axis: .vertical)`。

**文档（5）**

- `README.md`（新增）：2 分钟定位、架构图、仓库结构、启动与双端配对、功能矩阵、验收基线。
- `docs/user-guide.md`（新增）：按写冲突边界分项目标签、单写租约的当前边界、只跟大脑对接、
  角色管理、锁屏推送、归档 vs 删除、急停与恢复、常见问题。
- `docs/current-state.md`（新增）：schema v3 全 14 表、10 条 `/v0/*` 路由、9 个
  `POST /v0/commands` 动作、4 个 MCP 工具、双端能力、四家 Harness 最新实测事实（含
  DSF `compaction/*` 与 `dsh --profile headless` 全部已复核参数）、Wave 4 衔接清单。
- `docs/evidence/wave3b/HANDOFF_REPORT.md`（本文件）。
- `docs/templates/mcp-wiring.md`（更新）：动态角色（snapshot `roles` / upsert_role /
  delete_role / 默认 slot）、`--slot` 语义、APNs 六个启动参数模板，额度段写实为
  agy / codex 两个原生源与 DSF / MiniMax `unconfigured`。

**边界**：本轮没有改 Go 源码、`go.mod` / `go.sum`，没有 commit / push / 切分支，
没有重启运行中的 `pigeond serve`。项目里既有 17 个未提交文件（群归档/删除实现）
在本轮开始前已在工作区，保持原样。

## 3. 验收命令与结果（2026-12-27 本轮实跑）

| 命令 | 结果 |
|---|---|
| `go vet ./...` | exit 0 |
| `go test -race -count=1 ./...` | exit 0；9 个有测试的包全 `ok`（api/apns/archguard/core/mcp/protocol/quota/store/uds），共 93 个顶层 `Test` 函数；`TestWave2RedactionGuard` 随全量通过 |
| `cd apple/Packages/PigeonKit && swift test` | exit 0；61 tests，0 failures（HumanPresentation 11、Integration 1、Reducer 14、Store 23、ProtocolContract 12） |
| `xcodebuild ... -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build` | exit 0；`** BUILD SUCCEEDED **` |
| `xcodebuild ... -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build` | exit 0；`** BUILD SUCCEEDED **` |
| 本地签名 macOS Release（`-allowProvisioningUpdates`） | exit 0；`codesign --verify --deep --strict` 通过；`/Applications/Pigeon.app` 已更新并正常退出、重开 |
| 本地签名 iOS Release（`-allowProvisioningUpdates`） | exit 0；`codesign --verify --deep --strict` 通过；`xcrun devicectl device install app` exit 0（`App installed`） |
| `go test -count=1 ./internal/archguard -run 'TestWave2RedactionGuard|TestWave3aAppleBoundaries|TestWave3bApplePushEntitlementsAndDependencyBoundaries'` | PASS（3/3） |
| 对新/改文档按 archguard 同组脱敏正则扫描 | 0 命中 |
| `git diff --check` | exit 0 |

### 3.1 双端更新与运行态

- **Mac 应用**：先退出旧进程（正常 quit），清理 `/Applications/Pigeon.app` 后 `ditto` 新
  Release 包重装并 `open`。第一次增量覆盖时发现旧的 Debug 动态库残留导致签名资源校验失败，
  已通过整包替换修复；最终 `codesign --verify --deep --strict` 通过，app 进程存活并已重新
  连上 Hub（活跃 macOS 设备 `last_seen_at` 在本轮更新到 11:29）。旧配对保留。
- **iPhone**：Release 签名构建成功后用 `xcrun devicectl device install app` 安装到已连接
  的 iPhone 真机；安装器输出 `App installed`，exit 0。本轮重装没有修改设备上的配对/设置。
- **Hub**：`pigeond serve` 仍为同一个进程（未重启、未终止、未改启动参数）；`stopped=false`、
  `epoch=2`、schema `user_version=3`。当前活跃设备 1 台 macOS + 1 台 iOS，两台都已有
  64-hex APNs token；日志显示 `apns push enabled (env=sandbox)`。APNs 载荷和 entitlement
  为 `development` 环境。
- 当前工作区数据（收口时）：5 个 mission、6 个 session、9 条 message、3 个 gate
  （2 approved、1 invalidated）、4 个 role profile、8 条 device 记录（其中 2 条 active）、
  47 条 event。`sqlite_master` 业务表 14 张 + `sqlite_sequence`。

### 3.2 真机联调与阶段验收摘要

- **Tailscale**：`tailscale serve` 反代到 `127.0.0.1:8787`，确认只对 tailnet；未开启 funnel；
  未带设备 Bearer 访问本地/HTTPS `/v0/snapshot` 均为 401。
- **配对**：一次性配对码 180 秒、只用一次，消耗后只存 SHA-256；阶段 B 重启时保留了原有
  群聊与设备数据，之后旧 Mac 设备被撤销并重新配对，当前双端各 1 条 active 记录。
- **真实 MCP 冒烟**：通过 `pigeond mcp` stdio（`initialize` → `notifications/initialized` →
  `tools/call`）调用 `report(progress)`、`report(artifact)`、`ask_human(plan)` 成功；
  `ask_human` 约 100 ms 返回 `pending` 且在群里留下待拍板审批卡。全程 token 只在内存，
  未写入仓库或回执。
- **实机额度**：`GET /v0/quotas` 返回 200。`orchestrator (agy)` 为 `ok`、恰有 4 个窗口且无
  重复；`reviewer (codex)` 为 `ok`；`executor (dsf)`、`mapper (m4)` 为 `unconfigured`。
  此前 agy 3 秒超时已修为 15 秒；默认后台 30 秒刷新、60 秒 TTL，`Snapshot` 仍零阻塞。
- **schema v3 迁移**：阶段 B 升级前 `user_version=2`；升级后 `user_version=3`。迁移前
  2 mission / 2 session / 4 message / 5 device / 1 gate / 9 operation 的计数在迁移后保持不变；
  events 21 → 25（4 条来自默认角色 `role.upserted`），新增 4 个默认角色。
- **锁屏推送**：本轮确认服务端 APNs 装配（sandbox）、两份 entitlement 为 development、活跃
  双端各已上传 APNs token；`internal/apns` 的 HTTP/2 投递、JWT、410/400 清 token 由离线
  fixtures 测试覆盖。**本轮没有重新逐次目视确认 iPhone 锁屏横幅的实际呈现**，不把
  “已送达屏幕”算作已独立验证。
- **阶段 A/B 体验**：弹性偏置气泡、人类可读时间/角色/额度窗口、表单 `label + prompt:`、
  动态角色改名/色标/排序/启停/引擎绑定、额度热刷新均有 Swift 单测与双端编译覆盖。

### 3.3 已落地的边界（不是本轮被破坏的行为）

- `dispatch` 只写 queued run/operation，不会启动 Harness；当前 4 个 MCP 工具是唯一上行面。
- `leases` 的 `AcquireLease` / `ReleaseLease` / `CheckLease` 已在 core 中，但**没有**
  device command / MCP / admin 入口，`dispatch` 也不检查租约。对“同项目单写”的自动化
  强制属于 Wave 4；当下按项目标签执行人工串行约定。详见 [current-state](../../current-state.md) §9。
- 归档不可通过界面恢复；删除不可撤销。归档/删除都会让该群能力令牌立即失效。
- APNs 仅四类脱敏事件；不含聊天正文、审批问题/选项/理由/回复、结果正文或路径。

## 4. 复核入口

```sh
go vet ./...
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```

`pigeond serve` 状态只读复核：`./pigeond admin devices --socket ~/.pigeon/pigeond.sock`；
数据库只读查看 `PRAGMA user_version`（3）与 `control_state.stopped`（false）。
完整 API、表、命令和 Harness 事实见 [docs/current-state.md](../../current-state.md)。

## 5. 本轮收尾时的 `git status --short`

```text
 M apple/Packages/PigeonKit/Sources/PigeonKit/Models/PigeonModels.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift
 M apple/Packages/PigeonKit/Sources/PigeonKit/UI/RoleManagementView.swift
 M apple/Packages/PigeonKit/Tests/PigeonKitTests/PigeonReducerTests.swift
 M apple/Packages/PigeonKit/Tests/PigeonKitTests/PigeonStoreTests.swift
 M docs/templates/mcp-wiring.md
 M internal/api/api_test.go
 M internal/core/admin.go
 M internal/core/commands.go
 M internal/core/sync.go
 M internal/core/tokens.go
 M internal/protocol/sync.go
 M internal/store/queries.go
?? README.md
?? docs/current-state.md
?? docs/evidence/wave3b/
?? docs/user-guide.md
?? internal/core/missions.go
?? internal/core/missions_test.go
```

其中本轮只新增/修改：`MissionListView.swift`、`RoleManagementView.swift`、`README.md`、
`docs/user-guide.md`、`docs/current-state.md`、`docs/templates/mcp-wiring.md`、本文件；
其余为任务开始时已有的群归档/删除未提交改动。
