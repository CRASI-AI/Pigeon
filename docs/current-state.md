# Pigeon 当前系统权威现状（schema v3）

> 口径日期：2026-12-27 · 分支 `develop @ 53f4776` + 当前工作区的群归档/删除、表单文案与文档收口。
> 本文逐项对照当前源码，是当前系统现状的**单一权威入口**。
> 历史设计定稿 [architecture-baseline-v1.md](architecture-baseline-v1.md) 仍有价值，但其中
> “DSF 无显式压缩字段”“旧命令集只到 rearm”等内容已被后续波次实测/实现取代，**冲突时以本文为准**。

## 0. 一分钟速览

- **进程**：`pigeond serve` 单实例 Hub（实例锁 + SQLite WAL）；`pigeond mcp` 是无状态 stdio
  MCP 代理；`pigeond admin` 是本机 UDS 管理入口。
- **协议**：`v = "0.1"`；**SQLite schema `user_version = 3`**；HTTP/WS 默认完全不监听。
- **默认数据**：`~/.pigeon/` 下 `pigeond.db`（WAL）、`pigeond.sock`（0600）、`staging/` 与
  `objects/`（私有，0700）。
- **双端**：`PigeonKit`（macOS 14+ / iOS 17+，零第三方 Swift 依赖）与 `PigeonApp`
  多平台工程，共享一套模型、归并器、传输和 UI。
- **上行工具**：恰好 4 个：`report`、`ask_human`、`gate_wait`、`handoff`。
- **设备接口**：10 条 `/v0/*` 路由；除 `POST /v0/pair/complete` 外全部要求设备 Bearer。
- **命令**：`POST /v0/commands` 恰好 9 个动作：`create_mission`、`post`、`dispatch`、
  `decide`、`rearm`、`archive_mission`、`delete_mission`、`upsert_role`、`delete_role`。
- **已明确尚未落地**：Harness 下行执行 Adapter、四家遥测/压缩读取、Workspace 租约的对外
  申请入口、DSF / MiniMax 原生额度源。见 §9。

```text
Harness ──stdio MCP──► pigeond mcp ──UDS──┐
                                            ▼
SwiftUI Mac/iPhone ◄──HTTPS/WSS (Tailscale Serve，仅 tailnet)──► pigeond serve
                                                               ├─ SQLite WAL (schema v3)
pigeond admin / 本机 CLI ──UDS────────────────────────────────►└─ 额度缓存 / APNs 摘要
```

## 1. 运行时边界与固定约束

| 项 | 现状（代码为准） |
|---|---|
| HTTP 开关 | `pigeond serve` 不给 `--http-addr` 就完全不创建 HTTP 监听；给了也只允许回环、RFC1918、Tailscale `100.64.0.0/10` 或 IPv6 ULA，拒绝通配、公网、组播、link-local |
| UDS | `<data-dir>/pigeond.sock`，目录 0700、socket 0600；单实例文件锁先于 SQLite 打开；`pigeond mcp` 与 `pigeond admin` 都走它 |
| SQLite | `modernc.org/sqlite`，WAL、`foreign_keys=ON`、`synchronous=FULL`、`busy_timeout=5000`；最大连接数 1；schema 只向前迁移 |
| 恢复 | 启动时扫描并过期 gate/lease；发现上次非干净退出（缺少 running 标记）则**持久化 `stopped=true` 并 `epoch++`**，必须显式 rearm |
| 网络安全 | `pigeond` 进程固定回环 `NO_PROXY`；UDS 客户端明确禁用 HTTP 代理；HTTP API 不设置 CORS 头、没有通配绑定，响应统一 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff` |
| 协议信封 | `protocol.Version = "0.1"`；请求严格 JSON 解码（重复键拒绝）；所有设备变更以 `msg_id` 幂等、`expected_rev` 乐观并发 |
| 上限（默认） | HTTP 请求体：commands 1 MiB / stop 64 KiB / pair 16 KiB / APNs 16 KiB；消息 text 32 KiB；产物预览 256 KiB 默认、1 MiB 上限，源对象 8 MiB 上限；MCP 等待上限 20 秒；Capability Token 默认 5 分钟（`--ttl-seconds` 1–3600）；Lease 默认 30 秒、最长 5 分钟 |
| 运行时依赖 | `go.mod` 直接依赖仅 4 个：`coder/websocket`、`modelcontextprotocol/go-sdk`、`golang.org/x/sys`、`modernc.org/sqlite`；`go.mod` / `go.sum` 未在本轮改动 |

## 2. SQLite schema v3 全表（14 张业务表）

`PRAGMA user_version = 3`。v1 基线 DDL 不改写；v2 增加 `pairings`；v3 仅新增
`role_profiles` 与索引。SQLite 自带的 `sqlite_sequence` 不属于业务表。

| # | 表 | 关键列 / 约束 | 职责 |
|---:|---|---|---|
| 1 | `control_state` | `singleton=1`, `stream_id`, `epoch>=1`, `stopped∈{0,1}`, `rev>=1` | 全局单例行：事件流标识、代次、持久化急停位 |
| 2 | `missions` | `id PK`, `title`, `workspace_key`, `template_ref`, `ledger_rev`, `state`（`active`/`archived`）, `rev`, `created_at`, `updated_at` | 群聊（大主题） |
| 3 | `ledger_entries` | `mission_id`, `n`, `kind`, `item_key`, `body_json`, `source_ref`, `authority`, `supersedes_n`, `actor_id`, `created_at`；`PK(mission_id,n)` | 追加修订的活账本 |
| 4 | `runs` | `id PK`, `mission_id`, `policy_ref`, `scope_ref`, `baseline_ref`, `epoch`, `limits_json`, `turns`, `handoffs`, `attempts`, `active_ms`, `state`, `rev`, `created_at` | 一次人类授权的工作链与预算 |
| 5 | `sessions` | `id PK`, `mission_id`, `slot`, `generation`, `active`, `actor_id`, `binding_ref`, `native_ref`, `state`, `run_id`, `active_turn_id`, `rev`, `updated_at`；`U(mission_id,slot,generation)` | 短期能力席位、单回合串行锁 |
| 6 | `messages` | `id PK`, `mission_id`, `run_id`, `session_id`, `turn_id`, `author_id`, `kind`, `body_json`, `entity_ref`, `reply_to`, `op_id`, `created_at` | 群聊正文、审批卡/产物卡锚点（只追加） |
| 7 | `artifacts` | `id PK`, `mission_id`, `digest`, `bytes`, `media_type`, `object_key`, `source_path`, `baseline_ref`, `created_at`；`U(mission_id,digest)` | Hub 私有只读对象元数据 |
| 8 | `gates` | `id PK`, `mission_id`, `run_id`, `owner_session`, `turn_id`, `kind`, `intent_key`, `subject_hash`, `payload_json`, `state∈{pending_human,approved,rejected,expired,invalidated,consumed}`, `expires_at`, `decider_id`, `decision_json`, `consumed_op`, `rev`, `created_at`, `updated_at` | 人类门禁与裁决 |
| 9 | `operations` | `id PK`, `principal_id`, `msg_id`, `request_hash`, `kind`, `parent_id`, `run_id`, `session_id`, `turn_id`, `depth`, `epoch`, `payload_json`, `result_json`, `state`, `attempt`, `native_ref`, `rev`, `created_at`, `updated_at`；`U(principal_id,msg_id)` | 全系统幂等回执 / 待处理操作 |
| 10 | `events` | `seq INTEGER PRIMARY KEY AUTOINCREMENT`, `mission_id`, `kind`, `entity_ref`, `entity_rev`, `op_id`, `projection_json`, `at` | 全局有序、只追加的事件流（双端游标） |
| 11 | `leases` | `workspace_key PK`, `fence`, `owner_session`, `turn_id`, `epoch`, `expires_at`, `state`, `rev` | 按所属项目的单写租约；fence 只增不减 |
| 12 | `devices` | `id PK`, `name`, `platform`, `token_hash UNIQUE`, `apns_token`, `revoked_at`, `last_seen_at` | 已配对设备；只存 Bearer 的 SHA-256，不存明文 |
| 13 | `pairings` | `code_hash PK`, `expires_at`, `name`, `platform`, `used_at`, `created_at` | 一次性、短时配对码的 SHA-256 |
| 14 | `role_profiles` | `slot PK`, `display_name`, `description`, `color_token`, `provider_kind`, `sort_order`, `enabled`, `rev`, `created_at`, `updated_at` | 动态角色（展示名、色标、绑定引擎/额度源、排序） |

关键部分唯一索引与约束：

- `ux_sessions_active_slot`：`sessions(mission_id, slot) WHERE active=1` — 同一群同槽至多 1 条活跃代。
- `ux_sessions_native`：`sessions(actor_id, native_ref) WHERE native_ref<>''`。
- `ux_ledger_supersedes`、`ux_gates_open_intent`（未结门 `intent_key` 唯一）、
  `ux_gates_consumed_op`（同一消费操作唯一）。
- 另见 `ix_missions_workspace`、`ix_ledger_item`、`ix_runs_mission`、`ix_sessions_run`、
  `ix_messages_mission_time`、`ix_artifacts_mission_time`、`ix_gates_mission_state`、
  `ix_gates_owner_session`、`ix_operations_run_turn`、`ix_operations_run_kind`、
  `ix_events_mission_seq`、`ix_events_entity`、`ix_pairings_expires`、`ix_role_profiles_order`。
- `role_profiles` 首次种子只在“角色表为空且历史上从未出现 `role.upserted` / `role.deleted`”
  时写入，删空后重启不会复活。

## 3. HTTP / WebSocket API 全路由（10 条）

所有 `/v0/*` 走 `Authorization: Bearer <device-token>`，**唯一例外**是 `POST /v0/pair/complete`。
错误统一为 `{v, status:"error", error:{code,message,retryable}}`，按 `code` 映射 HTTP 4xx/5xx。

| 方法与路径 | 输入（query / body） | 返回与语义 |
|---|---|---|
| `GET /v0/snapshot` | 无 | 单读事务的 `Snapshot`：`stream_id`、`high_water`、`generated_at`、`control{epoch,stopped,rev}`、全部 `missions`（含 archived）、**active** `sessions`、未结 `gates`（`pending_human`/`approved`）、全部 `roles` |
| `GET /v0/events` | `after`（非负，默认 0）；`limit` 1–1000，默认 200 | `EventsBatch{v,stream_id,after,high_water,has_more,events[]}`；按全局 `seq` 只读补读 |
| `GET /v0/events/ws` | `after`；WebSocket 升级 | 文本帧 `hello` → 回放 `events` → 实时 `events`；每 15 秒 `heartbeat`；连接被撤销或设备失活即断 |
| `GET /v0/missions/{id}/messages` | `limit` 1–500，默认 100 | `MessageList`：按时间顺序返回**最新** `limit` 条；`has_more`、事务内 `high_water`；`gate.card` 的 body 以当前 gate 行为准；主动剔除 `staged_path` |
| `GET /v0/artifacts/{id}` | `max_bytes` 正整数，默认 256 KiB，上限 1 MiB | `ArtifactPreview`：只对 `text/*` / `application/json` / `application/x-diff` / `application/diff` 开只读预览；全对象复算 SHA-256；不返回本机路径；超限置 `truncated` |
| `GET /v0/quotas` | 无 | `QuotaList{v,generated_at,quotas[]}`；只读内存缓存，**永不阻塞**，不触发 Provider |
| `POST /v0/commands` | `DeviceCommand`：必填 `msg_id`、`action`、`expected_rev`，按 action 带字段 | 统一变更入口；`CommandResponse{v,msg_id,status,result,event_seq,replay}`；`msg_id` 按设备 principal 幂等 |
| `POST /v0/devices/apns` | `{apns_token}`（可空以清空） | 只更新**当前鉴权设备自己**的 APNs token，禁止指定其它 device id；返回更新后的 `DeviceView` |
| `POST /v0/stop` | 可选 `{reason,msg_id}` | 独立优先入口；`stopped=true, epoch++, rev++`，作废未决 gate、使租约失效、吊销全部内存能力令牌；重复调用幂等；返回 `stream_id/epoch/stopped/rev/event_seq` |
| `POST /v0/pair/complete` | `{code,name,platform}` | **唯一不鉴权**路由：消费一次性配对码，返回 `{v,device,token}`；明文设备 token 只在这里出现一次 |

WebSocket 帧只有三类：`hello`（新连接的游标与高水位）、`events`（回放/实时事件页）、
`heartbeat`（高水位与时间）。事件不推完整快照；客户端按事件归并，遇到不认识的变更再拉快照。

## 4. `POST /v0/commands` 全部动作（9 个）

公共信封 `DeviceCommand` 还包含可选的 `mission_id`、`gate_id`、`slot`、`text`、`title`、
`workspace_key`、`template_ref`、`subject`、`decision`、`reply_text`、`selected_option`、
`objective_ref`、`expected_epoch`、`display_name`、`description`、`color_token`、
`provider_kind`、`sort_order`、`enabled`。所有动作在全局急停时返回 `STOPPED`（`rearm` 除外）；
幂等键是 `("device:"+deviceID, msg_id)`：同请求回放 `replay=true`，同 `msg_id` 异请求返回
`ID_CONFLICT`。

| 动作 | 关键输入 | `expected_rev` | 效果 |
|---|---|---|---|
| `create_mission` | `title`, `workspace_key`, 可选 `template_ref`（空则 `core/0.1`） | 必须为 0 | 新建群并写 `mission.created`；标题/项目 tag 是自由文本，不校验路径 |
| `post` | `mission_id`, `text`（≤32 KiB） | 当前 `missions.rev` | 追加人类消息 `chat.human`，升 `missions.rev`，写 `message.appended`；archived 群返回 `DENIED` |
| `dispatch` | `mission_id`, 可选 `slot`（默认 `executor`）, 可选 `objective_ref` | 当前 `missions.rev` | **只登记**一条 active run、queued dispatch operation、`command.dispatch` 消息与 `dispatch.recorded` 事件；**不会唤起 Harness** |
| `decide` | `gate_id`, `subject`, `decision`（`approve`/`reject`）, 可选 `reply_text`/`selected_option` | 当前 `gates.rev` | 校验 subject、门状态与并发；记录裁决与事件；已结门不可覆盖 |
| `rearm` | `expected_epoch`（必填，当前 epoch） | 当前 `control_state.rev` | 显式清 `stopped` 并写 `control.rearmed`；**不复活**旧 gate / lease / capability token |
| `archive_mission` | `mission_id` | 当前 `missions.rev` | `state=archived`；同一事务作废该群未决 gate、结束活动 session、释放租约；提交后吊销该群能力令牌；写 `mission.archived`。历史消息与产物预览仍只读可用，写操作被拒 |
| `delete_mission` | `mission_id` | 当前 `missions.rev` | 永久删除群及其 Pigeon 记录：gates / messages / artifacts / sessions / runs / ledger_entries / missions；保留全局事件与幂等回执；提交后仅删除**该群独占**的产物对象；写 `mission.deleted`；不可恢复 |
| `upsert_role` | `slot`, `display_name`（≤64）, `description`（≤240）, `color_token`（7 色之一，空默认 `blue`）, `provider_kind`（空或 ≤32 的合规代号）, 可选 `sort_order`/`enabled` | 新角色 0；已存在角色为当前 `role_profiles.rev` | 校验 slot（`^[a-z][a-z0-9._-]{0,63}$`）与字段；写 `role.upserted`；提交后触发额度 `Reconfigure` 钩子 |
| `delete_role` | `slot` | 当前 `role_profiles.rev` | 只删 `role_profiles` 行；历史消息/会话不动；写 `role.deleted`；提交后触发额度热重建 |

归档/删除的细节：

- 归档事务在同一事务内：把 mission 置 `archived` → 作废该群未决 gate → 结束 active session →
  释放 owner 为该群 session 且 `state=active` 的 lease → 追加 `mission.archived` 事件；
  能力令牌吊销发生在**事务提交后**。
- `delete_mission` 先 `ReleaseMissionLeases`，再按外键顺序删
  `gates → messages → artifacts → sessions → runs → ledger_entries → missions`；
  只有其他群不引用的 `object_key` 才在提交后尝试删除（严格校验单路径组件、在 `ObjectsDir` 内、
  只接受普通文件）。
- `archive_mission` 之后：`post`、`dispatch`、`admin create-run`、`admin attach-observe`
  都会返回 `DENIED`；`GET /v0/missions/{id}/messages` 与 `GET /v0/artifacts/{id}` 仍可读。
- 当前**没有** `unarchive` / `restore_mission` 动作，也没有 `refresh` 动作。

## 5. 上行 4 个 MCP 工具

`pigeond mcp --socket <path>` 从 `PIGEON_TOKEN` 读取短时 Capability Token；不打开 SQLite、
不监听网络、不读 quota/device 令牌库，只经 UDS 把原始参数转发给 Hub；stdout 只写 MCP 协议。

每个工具共用 `Envelope` 的必填字段：`v`、`msg_id`、`mission_id`、`run_id`、`session_id`、
`generation`（整数 ≥1）、`turn_id`、`caused_by`、`body`。

| 工具 | `body` | 语义 / 边界 |
|---|---|---|
| `report` | `kind=progress {phase,text}` / `artifact {staged_path,digest,media_type,size?}` / `ready {pack_digest,scope_ref,next_ref}` / `done {outcome,artifact_ids[]}` | 进度、只读产物登记（脱离事务安全复制 + SHA-256 校验）、报告就绪、自报完成；**自报 `done` 永不关闭人类门** |
| `ask_human` | `kind=question|plan|scope_change|risk`、`question`、`options[]?`、`proposal_ref?`、`reason?`、`wait_ms`（0–20000） | 建/复用未结 gate，把会话置 `WAITING_HUMAN`；有限等待后返回 `pending` 不是错误、也不是同意 |
| `gate_wait` | `gate_id`（必填）、`wait_ms`（0–20000） | 只读有界长轮询，返回门当前 state/rev/reply 等；超时 `pending` |
| `handoff` | `target_slot`、`objective_ref`、`artifact_ids[]`、`acceptance_ref`、`session_mode=new|resume` | 只记录交接提议；做根预算、门禁与折返保护后返回 `queued` / `held` / `rejected`；**不是自动执行** |

Capability Token 由 `pigeond admin attach-observe` 签发（默认 300 秒，`--ttl-seconds` 1–3600），
绑定 mission / run / session / generation / slot / epoch；Hub 只在内存保存哈希，不写入
`operations` / 事件 / 交接包。全局急停会吊销全部内存令牌；归档/删除群会吊销该群令牌。
`pigeond admin` 子命令全集：`create-mission`、`create-run`、`attach-observe`、`pair`、`devices`、
`revoke-device`、`update-device-apns`、`decide`、`stop`、`rearm`（另有 `help`）。

## 6. 双端客户端能力

`apple/Packages/PigeonKit`（Swift tools 5.9，`.macOS(.v14)` / `.iOS(.v17)`）零第三方包：
`Models / State / Transport / Storage / UI` 同源共享；`apple/PigeonApp` 是一个 Multiplatform
target。两端都支持下表能力（除非注明）。

| 能力 | 已实现 |
|---|---|
| 配对与凭据 | 一次性配对码 → `POST /v0/pair/complete`；Bearer 存 Keychain（`AfterFirstUnlockThisDeviceOnly`、不同步 iCloud）；Keychain service 由 Bundle ID 派生并兼容旧 service 一次性迁移（`53f4776`）；URL/设备元数据只存 UserDefaults；任何 401 清除令牌并回配对页 |
| 同步 | 启动按 `snapshot → 每群 messages → WS after=cursor`；`scenePhase == .active` 或断线恢复时先 `GET /v0/events?after=` 补读再重连；离线显示最后同步时间，禁止排队写 |
| 群聊与状态 | 按 `workspace_key` 分组（已归档折叠组）；`待拍板 N`、`已急停` 徽标；在线状态、席位灯（角色名/状态）、短时间/人类化文案 |
| 新建群 | 只保留「群聊名称」「所属项目」两个 `label + prompt:` 字段；已有项目点选胶囊；辅助说明；**已彻底移除「高级设置」与 `template_ref` 输入**；提交静默使用 `core/0.1` |
| 群聊 | 人/系统消息气泡、弹性偏置（窄屏不溢出）、发送人类消息（在线且非急停才可写）；顶部席位与急停按钮（二次确认） |
| 审批门 | `gate.card` 选项、补充回复、批准/拒绝；以服务端回执和事件为权威；已结门禁用按钮；`ask_human` 超时只是 pending |
| 产物 | 只读预览 sheet；SHA-256、截断状态、易读字节数；`artifact_ids` 来自 `report.artifact` |
| 全局急停/恢复 | 群列表与群聊横幅「全局已急停；未拍板审批已作废」→「恢复运行」二次确认；离线/已停时按钮禁用；恢复不会重开旧门 |
| 角色管理 | macOS「全局→角色管理」与 iOS「角色」Tab；新建/编辑 sheet：`角色名称` / `职责说明` 为 `label + prompt:`、7 色色标、引擎/额度源 Picker、启用开关、排序上下移、删除二次确认、高级标识（新建自动 `role_<…>`，编辑只读）；离线/急停禁用 |
| 额度 | 按角色展示真实 Provider 缓存；窗口人类化（`周额度` / `5 小时窗口`）；`unconfigured` 显示「暂未接入」；离线/错误显示友好说明 |
| 群生命周期 | 群聊右上角菜单「归档群聊」/「解散并删除群聊」；归档后只读横幅 + 输入框禁用；删除后双端移除该群（iOS 退出群聊、Mac 自动切下一个活跃群）；已归档组可展开读取 |
| 锁屏推送 | 「配对与连接」页「锁屏推送提醒」：请求系统通知权限 → 注册 APNs → 通过 `POST /v0/devices/apns` 上传/补传；前台仍展示横幅/列表/声音；点击通知按 `mission_id` 跳群并 `resumeFromForeground()`；权限被拒时去系统设置 |
| 导航 | 共享 `PigeonRootView`：macOS `NavigationSplitView`（侧栏 + 详情）；iOS `TabView` 四页：群聊 / 额度 / 角色 / 连接，进入群聊后隐藏 Tab 栏 |

## 7. 额度与 APNs 的当前实现

### 7.1 额度（只读、非阻塞缓存）

- 角色表是额度卡的唯一来源：按 `sort_order` 遍历启用角色。`provider_kind == "agy"` 走
  `quota.NewAgyProvider`（可带 `--agy-proxy`，仅向子进程注入代理；解析
  `agy usage --json` 的 groups/buckets 以及 response TSV）；`provider_kind == "codex"` 走
  `quota.NewCodexProvider`（只读扫描最新 `.codex/sessions/**/rollout-*.jsonl` 的
  `event_msg/token_count.rate_limits`，`--codex-sessions-dir` 可改根目录）。
- `provider_kind` 为空或 `none` → 不出额度卡；`dsf` / `m4` / 其它未接引擎 →
  `EmptyProvider` 诚实 `unconfigured`，不借用其它账号数据；禁用角色不出现。
- 聚合器默认后台每 30 秒刷新，缓存 TTL 60 秒，单次超时 15 秒；`GET /v0/quotas` 只读内存
  缓存，刷新失败保留旧数据并置 `stale`；状态只有
  `ok | stale | unavailable | unconfigured`，窗口只有 `remaining_percent`（非金额）。
- 角色 upsert/delete 后通过 `SetRolesChangedHook` 触发 `Aggregator.Reconfigure`：未变的
  `(slot, providerName)` 保留缓存，新增/换绑立即种子化并在后台刷新，被删 slot 移除。

### 7.2 APNs 锁屏推送（Wave 3b）

- 启动参数（全可选）：`--apns-key-file`、`--apns-key-id`、`--apns-team-id`、`--apns-topic`、
  `--apns-env`（默认 `sandbox`）、`--apns-proxy`。`--apns-key-file` 为空时静默关闭；
  非空时前四个必填；`.p8` 永远不入仓库。实现为 Go 标准库 ES256 provider JWT
  （45 分钟缓存、HTTP/2、64 容量异步队列、10 秒单请求超时、无效 token 自动清空）。
- 只有 4 类事件触发：`gate.created`、`report.ready`、`report.done`、`control.stopped`。
  载荷仅固定类别标题、去除换行并按 rune 截断 ≤36 字的 mission 标题（空则固定提示语）、
  `kind`、`mission_id`、可选 `gate_id`；**不含**问题/选项/原因/回复/正文/路径。
- 客户端 entitlement 只有两份平台文件：iOS `aps-environment = development`、macOS
  `com.apple.developer.aps-environment = development`；当前是开发环境，未做生产分发切换。
  `POST /v0/devices/apns` 只能改当前设备自己的 token。
- 设备表只存 `apns_token` 值（服务端需要投递），不向客户端快照返回；`DeviceView` 仅在
  本地 `pigeond admin devices` 输出中带有 `apns_token` 字段。设备 token 与 Bearer 是两套
  不同凭据。

## 8. 四家 Harness 的最新实测事实

以下为 2026-12-27 对既有实测记录与当前工作区代码的归并；四家**全部**已确认有显式压缩事件，
不再使用“token 骤降指纹”作为主判据。旧版 `phase0` 与 `architecture-baseline-v1.md` 中
“DSF 未发现显式压缩字段”的结论已被本轮事实取代。

| 家族（默认角色） | 最新实测：显式压缩事件 | 本地遥测落点 | 当前 Pigeon 接入 |
|---|---|---|---|
| **Neon / Antigravity (`agy`)**（大脑） | `type = CHECKPOINT`；`source = SYSTEM`，`status = DONE`，content 以 `# Resuming from a compaction` 开头；自带 input/output/cache_read token | `brain/<uuid>/.system_generated/logs/**.jsonl`；每条含 `input_tokens` / `output_tokens` / `cache_read_tokens` | 额度：`agy usage --json`（经 `--agy-proxy`）；MCP 上行可配。下行 Adapter 未接 |
| **Codex**（评审） | 顶层 `compacted` 记录 + window 链（`window_number` / `window_id` / `previous_window_id` / `compaction_response_id` 等）；另有 `response_item/compaction`（加密 `encrypted_content`） | `~/.codex/sessions/.../rollout-*.jsonl`，逐轮 token + `model_context_window`；额度：`event_msg/token_count.rate_limits` | 额度：本地 rollout 只读扫描（`--codex-sessions-dir`）；MCP 上行可配。下行 Adapter 未接 |
| **DSF / DeepSeek Harness**（执行官） | `compaction/start` → `compaction/prune` → `compaction/summary` → `compaction/end`（`compactionId`、`shadowedRange`、`shadowedSeqs`、`shadowedTokenCount`、`usage` 等） | `~/.dsh/sessions/.../session.v4.jsonl.zstd`，逐轮 `data.usage` + `contextWindow` | 额度：当前 `unconfigured`；MCP 上行可配。`dsh --profile headless` 可执行但未接入下行 |
| **MiniMax Code (`mcode`)**（测绘） | `role = compactionSummary`（另有 `tokensBefore`、`tokensBeforeSource`、history artifact 的 `parentSnapshot.compactionId`）；13/57 个样本会话含 24 处 | `~/.minimax/v2/sessions/.../messages.jsonl` + `runtime-state.sqlite` | 额度：当前 `unconfigured`（`mcode` 无 `usage/quota` 子命令）；MCP 上行可配；本机已装 `mcode 0.9.2`（`~/.minimax-code/bin/mcode`），支持 `mcode exec --cwd --session --output-format stream-json --permission smart|full|off` 与 `mcode acp` stdio 协议，尚未接入下行 |

### DSF 的 `dsh --profile headless` 最新 CLI 事实（本轮 `--help` 复核）

```text
dsh --profile headless [options] [task...]
```

- `--json`：stdout 改为 newline-delimited run events，而不是最终消息；
- `--session-id <id>`：续用已持久化的 Session（未知 id 报错）；
- `--permission-mode <preset>`：按配置选择权限预设（续跑时也可用）；
- `--approval-policy <policy>`：选预设后设置审批行为，取值 `ask` 或 `never`；
- `--add-dir <path>`：在 workspace-write 下追加允许的物理绝对目录，可重复；
- `task` 位置参数多词会拼接；单独 `-` 表示从 stdin 读任务。另有 `-h` / `--help`。

## 9. Wave 4 衔接清单（尚未落地，不要提前当成功能）

1. **下行 Harness Adapter / 执行器**：`dispatch` 目前只写 run 与 queued 操作，没有 worker
   真正启动 Codex / Antigravity / DSF。需要新增 `internal/adapter/*`（不得反向污染
   `internal/core` 的 INV-1），并遵守人类门禁、预算、epoch 与 Capability Token 边界。
2. **把单写租约接进入口与执行链**：`internal/core/lease.go` 已有 `AcquireLease` /
   `ReleaseLease` / `CheckLease`（fence、owner session+turn、epoch、TTL），但**没有**
   device command / MCP / admin 入口，`dispatch` 也不检查租约。Wave 4 应在派发前取得
   `workspace_key` 租约，并在真正写点执行 `CheckLease`；随后才能把“同项目单写”从纪律
   变成自动护栏。
3. **四家 SessionTelemetry**：读取并归一 Neon `CHECKPOINT`、Codex `compacted`、
   DSF `compaction/*`、MiniMax `compactionSummary` 的显式压缩事件，以及每轮 usage/上下文
   窗口；产出只读遥测表与群内上下文保鲜信息（不再做骤降猜测）。
4. **活账本换血闭环**：现有 `handoff` 仅记录提议；需要在下行 Adapter 上真正消费“换新
   session / resume”并把 Ledger + 仓库基线组装进交接包，保证旧会话不覆盖事实。
5. **DSF / MiniMax 原生额度源**：当前只有 `agy` 与 `codex` 两个 Provider；DSF 的会话
   用量与 MiniMax 的 quota 事实尚未接入；继续保留 `unconfigured`，不要用其它账号数据填充。
6. **DSF headless 驱动**：用 `--json` 消费运行事件、`--session-id` 续跑、
   `--permission-mode` / `--approval-policy` 映射人类门禁、`--add-dir` 控制允许目录；
   先做薄管道与失败隔离，再考虑 ACP/长驻模式。
7. **补齐本轮之后的验收**：把当前工作区未提交的归档/删除与文档收口纳入提交基线；为
   APNs 生产环境、租约强校验、下行链路补机械测试。APNs 目前只有 sandbox 开发 entitlement。

口径来源：`internal/store/schema.go`、`internal/api/server.go`、`internal/protocol/sync.go`、
`internal/core/commands.go` / `missions.go` / `roles.go`、`internal/mcp/server.go`、
`internal/quota/*`、`internal/apns/client.go`、`apple/Packages/PigeonKit` 与
`apple/PigeonApp`，以及本轮 Go/Swift/Xcode 验收输出（见
[evidence/wave3b/HANDOFF_REPORT.md](evidence/wave3b/HANDOFF_REPORT.md)）。
