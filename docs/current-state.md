# Pigeon 当前系统权威现状（schema v6）

> 口径日期：**2027-01-01** · 分支 `develop` / `main` · Wave 7f + 性能与只读 WAL 收口。
> 本文逐项对照当前源码，是当前系统现状的**单一权威入口**。
> 历史设计定稿 [architecture-baseline-v1.md](architecture-baseline-v1.md) 仍有价值，但其中
> 命令集、路由数、schema 版本与部分 Wave 4 衔接项已被后续波次取代，**冲突时以本文为准**。

## 0. 一分钟速览

- **进程**：`pigeond serve` 单实例 Hub（实例锁 + SQLite WAL）；`pigeond mcp` 是无状态 stdio
  MCP 代理；`pigeond admin` 是本机 UDS 管理入口。
- **协议**：`v = "0.1"`；**SQLite schema `user_version = 6`**；HTTP/WS 默认完全不监听。
- **默认数据**：`~/.pigeon/` 下 `pigeond.db`（WAL）、`pigeond.sock`（0600）、`staging/` 与
  `objects/`（私有，0700）。
- **三端**：`PigeonKit`（macOS 14+ / iOS 17+，零第三方 Swift 依赖）与 `PigeonApp`
  多平台工程，共享一套模型、归并器、传输、Storage 和 UI，覆盖 Mac、iPad 与 iPhone。
- **上行工具**：恰好 4 个：`report`、`ask_human`、`gate_wait`、`handoff`。
- **设备接口**：**20 条** `/v0/*` 路由；除 `POST /v0/pair/complete` 外全部要求设备 Bearer。
- **命令**：`POST /v0/commands` 恰好 **14 个动作**：`create_mission`、`rename_mission`、`post`、
  `dispatch`、`decide`、`rearm`、`archive_mission`、`delete_mission`、`upsert_role`、
  `delete_role`、`upsert_workspace`、`delete_workspace`、`bind_session`、`unbind_session`。
- **Wave 5e 新增**：鉴权只读工作区文件预览 `GET /v0/missions/{id}/files`；客户端拦截
  Markdown 里的 `file://` 文档/代码链接并按 Markdown/代码/文本格式渲染。
- **Wave 5f 新增**：Mac 本机配对管理（方案 A：`LocalPairingAdmin.swift` 与 Mac 客户端
  本机签发/设备卡片；方案 B：`scripts/pigeon-pair.sh`），只走本机 `pigeond admin` 私有
  UDS，远程 HTTP `/v0/*` 路由数不变（仍为 20 条）；全端支持「跟随系统 / 浅色 / 暗黑」
  外观切换并持久化在本机。
- **Wave 5g 新增**：三端导航重构——iPhone 精简为「议题 / 额度 / 设置」三个底部 Tab；
iPad 常规宽度与 Mac 共用 `SidebarShellView` 双栏侧边栏（按 `workspace_key` 分组活跃议题
与已归档折叠组，全局区固定为全局额度 / 工作区 / 角色管理 / 设置）；原「配对与连接」页
升级为「设置」页并集中外观、连接、推送与设备管理；全端用户可见文案统一使用「议题」，
底层协议字段与 Swift 类型名保持不变。
- **Wave 5j 新增**：角色管理清理过时引擎文案并统一展示四家引擎；每个角色可配置系统默认
  模型、默认推理层级与默认授权档位。SQLite schema v5 仅对 `role_profiles` 追加三列并向前
  无损迁移；角色默认值随 `Snapshot.Roles`、`role.upserted` 事件与 `upsert_role` 命令全端
  同步。议题输入栏按 `(missionID, slot)` 在本机记住最近一次选择的模型、推理层级与授权
  档位，未单独设置时自动沿用角色默认值（授权档位再回退到工作区默认）。
- **Wave 5k 新增**：本机私有 UDS 管理命令 `pigeond admin reload`：停止接收新派发、等待
  在途执行结束，保留 400ms 响应/事件/推送缓冲后干净退出（`control_state.stopped = 0`），
  配合 LaunchAgent `KeepAlive=true` 自动拉起新的二进制；启动恢复增加会话与报告对账：
  活跃且 `state='running'` 的会话复位为 `idle` 并清空 `active_turn_id`，为活跃未归档议题里
  无后续 `report.done` 或 `command.dispatch` 的断尾 `report.progress` 补写带重启中断说明的
  `report.done` 与 `message.appended` 事件。
- **Wave 5o 新增**：角色默认执行配置补齐「默认会话续接」（SQLite schema v6 对
  `role_profiles` 追加 `default_session_mode`，取值 `''`/`resume`/`new`）与 Codex 引擎级
  `DefaultEfforts`（跟随引擎默认模型时也可配置角色/议题推理程度）。议题输入栏的会话模式、
  模型、推理程度与权限档位按角色分别解析并记住：当前议题覆写 → 角色全局默认 → 系统默认
  （会话模式固定回退 `.resume`）。
- **Wave 5n 新增**：聊天滚动稳定化与 Markdown 解析缓存。
- **Wave 5o-A 新增**：同议题兄弟上下文注入、外部运行写冲突防护与 Antigravity CLI 会话库扫描。
- **Wave 5p 新增**：自动发现默认跳过 macOS TCC 受保护目录（显式绑定豁免），并新增
  `scripts/pigeon-build-reload.sh` 实现本机稳定签名构建、原子替换与 `admin reload` 热更。
- **Wave 6a 新增**：纯客户端弱网自愈与全天候连接稳定性。新增 `NetworkPathMonitor.swift`
  感知 Wi-Fi / 蜂窝 / VPN 接口切换；HTTP 托管连接池支持即时重置与幂等安全重试（仅 GET 与
  幂等 POST，一次性配对及 4xx/5xx/取消/解码错误不重试）；WebSocket 35 秒心跳看门狗主动
  中止半开死链；Store 按切网事件防抖重连，传输类命令报错触发重连并在同步成功后自动清除；
  离线横幅支持手动重试、错误条支持关闭与手动清除。
- **Wave 6b 新增**：APNs 锁屏推送升级为结构化元信息方案 A（零正文上云）。
  `Hub.PushEventMetadata` 在单读事务内只提取议题标题、工作区键、角色展示名、转派目标角色名、
  门禁类型、报告成败态（含外部会话同步）与产物数量；`internal/apns` 仅将这些白名单字段渲染成
  标题 / 副标题 / 中性短说明，并统一清洗换行与控制字符、按 rune 截断，`CollapseID` 仍只由
  `kind` / `mission_id` / `gate_id` 派生。全端弹窗统一右上角 `×` 关闭（保留原生下拉 / 点空白区
  dismiss 与系统破坏性确认框）；已有角色与工作区编辑改为即选即生效自动保存（选择类立即保存、
  文本类 500ms 防抖并在关闭时补存，角色保存使用串行合并队列且每次从 `store.roles` 读取最新
  `rev` 乐观锁；新建仍保留明确主按钮）。
- **Wave 6c 新增**：Mac 本机配对管理收口。`pigeond admin` 新增仅限已撤销设备的
  `delete-device` 与 `prune-revoked-devices`，均只走本机私有 UDS；Mac 客户端「已配对设备」
  主列表只展示活跃设备，已撤销记录默认折叠并支持单条删除与一键清空。远程 HTTP `/v0/*`
  路由数保持 20 条，SQLite schema 与 `internal/mcp` 不变。
- **Wave 6d 新增**：APNs 锁屏脱敏首句摘要（方案 B，默认关闭）。`pigeond serve` 新增
  `--apns-preview=none|summary`（默认 `none`），也可由本机私有文件
  `<data-dir>/apns-preview.mode` 写入 `summary` 开启，显式参数优先；仓库默认仍保持零正文
  上云基线，`summary` 模式下 Body 展示强制脱敏且 ≤ 80 字的首句摘要。
- **Wave 6e 新增**：聊天流改为非懒加载 `VStack` 窗口分页（默认 25 条、每次展开 25 条）+
  底部哨兵，根治超长消息下的滚动空白与游标错位；后续性能批次将首屏默认窗口调整为 12 条，
  每次展开仍为 25 条。
- **Wave 7a 新增**：P0 并发与双端止血——派发执行校验原始 `operation.epoch`，
  `HandleDispatch` 临界区内原子完成写冲突判定与占位，写租约
  `RenewWorkspaceLease(expectedFence)` 失败即取消并等待协程退出后释放；外部观察水位
  决策纯函数化并在写事务内复核会话/turn 所有权，遥测完整 UUID 精确匹配（短引用仅唯一
  命中才返回）；Swift 输入栏在点击时冻结不可变 `ComposerIntent` 与 `draftRevision`，
  防异步传图切角色漂移与误清草稿，事件投影补 `mission_rev` 并单调合并。
- **Wave 7b 新增**：`internal/archguard` 升级（修正 `isStdlib` 对 `pigeon/internal/...`
  的误判、把额度 HTTP 客户端移出 `internal/protocol`、补 protocol 纯净/observer 只读
  与 INV-1 引擎中立守卫）；新增 stdlib-only 零依赖的 `internal/engine` 作为四家
  引擎唯一静态能力/别名表，Swift `EngineRegistry` 逐字段镜像，
  adapter/discovery/telemetry/observer/cmd 统一读取。
- **Wave 7c 新增**：同包拆分 Go 巨石（`core/gates.go`、`discovery/discovery.go`、
  `adapter/manager.go`、`cmd/pigeond/main.go`、`store/queries.go` 等）；抽取
  `internal/rosqlite`（唯一 immutable 只读 SQLite 打开器）与 `internal/pollcache`
  （quota/telemetry 共用后台轮询缓存引擎）并补齐 rosqlite 唯一入口与 pollcache 叶包
  守卫；角色刷新重建串行合并并隔离 panic，
  reload 与信号退出统一走同一排空协调器。
- **Wave 7d 新增**：`PigeonStore` 收口为门面并清理 7 个零消费 `@Published`，连接状态/
  时间戳由 `ConnectionCoordinator` 去重，快照/消息刷新由 `MissionRefreshCoordinator`
  按代际与单调序号仲裁；`MissionChatView` 拆为 Header/Timeline/MessageRow/Composer/
  TelemetryPopover，消息行改用不可变 `MessageRowDisplayModel` 且不再逐行观察 Store；
  `MarkdownDocument` 移出 `UI/` 到 `State/`；保留非懒加载窗口 `VStack` 与底部哨兵滚动，
  首屏窗口在后续性能批次由 25 条调整为 12 条（每次展开仍 25 条）。
- **Wave 7e 新增**：`report.done` 增量扩展可选结构化字段 `outcome_status` / `origin` /
  `truncated`（`omitempty`），新旧双格式兼容；推送分类优先结构化字段并对历史行回退旧
  前缀启发式，`interrupted` 归入 `failed` 类别、`external_sync` origin 归入
  `external_sync` 类别；新增跨端共享脱敏契约夹具
  `testdata/contracts/report_done_fixtures.json`（6 个新格式 + 3 个历史格式用例）。
  **SQLite schema 仍为 `user_version = 6`（15 张业务表），Wave 7 未新增迁移；远程 HTTP
  `/v0/*` 仍恰好 20 条路由，Wave 7 未增删路由。**
- **Wave 7f / 性能 / 只读 WAL 新增**：安全与一致性收口（执行启动与急停仲裁、`failClosed`
  全入口拦截、租约归属校验、审批工作区范围摘要、客户端 `pairingEpoch` 跨服隔离、HTTP
  读/控通道拆分与状态单调合并）；三端议题秒切优化（长消息解析前折叠预览、首屏 12 条、
  Markdown 缓存 256/2048 项与 8 MB 上限、时间线与消息行 `.equatable()` 隔离、`O(N+M)`
  投影）；`internal/rosqlite` 以单例只读 `vfs.New` 叠加已提交 WAL 帧，写锁前即时复核
  陈旧会话并附跨议题名。SQLite schema、20 条路由、14 个命令与 4 个 MCP 工具均未变。

```text
四家 Harness（MCP 上行 / CLI 下行 / 本地只读存储）
        │
        ├─ stdin/stdout MCP ─► pigeond mcp ── UDS ──┐
        ├─ 统一执行器 adapter.Manager ───────────────┤
        └─ discovery / telemetry / observer ─────────┤
                                                     ▼
SwiftUI Mac/iPad/iPhone ◄── HTTPS/WSS（Tailscale Serve，仅 tailnet）──► pigeond serve
                                                                 ├─ SQLite WAL（schema v6）
pigeond admin / 本机 CLI ── UDS ─────────────────────────────────┤─ core / quota / APNs
                                                                 └─ adapter / observer 进程内桥接
```

## 1. 运行时边界与固定约束

| 项 | 现状（代码为准） |
|---|---|
| HTTP 开关 | `pigeond serve` 不给 `--http-addr` 就完全不创建 HTTP 监听；给了也只允许回环、RFC1918、Tailscale `100.64.0.0/10` 或 IPv6 ULA，拒绝通配、公网、组播、link-local |
| UDS | `<data-dir>/pigeond.sock`，目录 0700、socket 0600；单实例文件锁先于 SQLite 打开；`pigeond mcp` 与 `pigeond admin` 都走它；`pigeond admin reload` 的回调只在此 `0600` UDS 上注册，远程 HTTP `/v0/*` 路由数保持 20 条 |
| SQLite | `modernc.org/sqlite`，WAL、`foreign_keys=ON`、`synchronous=FULL`、`busy_timeout=5000`；最大连接数 1；schema 只向前迁移 |
| 恢复 | 启动时扫描并过期 gate/lease；把 `active=1` 且 `state='running'` 的遗留会话复位为 `idle`（清空 `active_turn_id`），并为活跃未归档议题中断尾的 `report.progress` 补写 `report.done`；发现上次非干净退出（缺少 running 标记）则**持久化 `stopped=true` 并 `epoch++`**，必须显式 rearm |
| 网络安全 | `pigeond` 进程固定回环 `NO_PROXY`；UDS 客户端明确禁用 HTTP 代理；HTTP API 不设置 CORS 头、没有通配绑定，响应统一 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`（图片 raw 响应例外，设置私有短缓存的 Content-Type/nosniff） |
| 协议信封 | `protocol.Version = "0.1"`；请求严格 JSON 解码（重复键拒绝）；所有设备变更以 `msg_id` 幂等、`expected_rev` 乐观并发 |
| 上限（默认） | HTTP 请求体：commands 1 MiB / stop 64 KiB / pair 16 KiB / APNs 16 KiB；消息 text 32 KiB；派发指令 32 KiB；聊天回复内联上限 128 KiB（超限回落为 `text/markdown` 只读产物卡）；产物预览 256 KiB 默认、1 MiB 上限，源对象 8 MiB 上限；图片上传单张 10 MiB、单条派发最多 4 张；工作区文件预览 128 KiB；MCP 等待上限 20 秒；Capability Token 默认 5 分钟（`--ttl-seconds` 1–3600）；Lease 默认 30 秒、最长 5 分钟；会话历史默认 40 条、最多 100 条，每条内容 16 KiB 上限 |
| 运行时依赖 | `go.mod` 直接依赖仍只有 4 个：`coder/websocket`、`modelcontextprotocol/go-sdk`、`golang.org/x/sys`、`modernc.org/sqlite`；`go.mod` / `go.sum` 字节未变 |
| 中立性 | `internal/core` 与 `internal/store` 不出现任何引擎/模型名，也不导入 adapter/quota/telemetry/mcp；工作区绑定把引擎专属提示隔离在 `provider_hints` 中性 map 中 |

### 1.1 16 个 Go 包职责矩阵

`cmd/pigeond` 是唯一可执行入口；`internal/uds/client` 是 UDS 的轻量客户端子包。其余
**16 个顶层 Go 包**职责如下：

| # | 包 | 职责与边界 |
|---:|---|---|
| 1 | `internal/core` | 领域内核：议题/角色/会话/门禁/账本/租约/事件/工作区绑定/只读文件预览；INV-1 中立，内部包只依赖 protocol 与 store，另在 `artifact.go` 直接导入第三方 `golang.org/x/sys/unix` |
| 2 | `internal/store` | SQLite schema v6、向前迁移、短事务 DAO 与幂等事件/操作存储 |
| 3 | `internal/protocol` | 冻结 v0.1 JSON 信封、同步/历史/工作区模型、错误码、健康分档与图片/额度协议类型 |
| 4 | `internal/api` | 唯一 TCP/WebSocket 监听面：20 条 `/v0/*` 路由、设备 Bearer 鉴权、配对与只读查询 |
| 5 | `internal/mcp` | 无状态 4 工具 stdio MCP 代理；不碰 SQLite、不监听网络、只经 UDS 转发 |
| 6 | `internal/adapter` | 四家统一执行器 Manager、Runner 能力目录、进程组清理、子进程环境隔离、模型目录与跨角色派发桥接 |
| 7 | `internal/discovery` | 四家本地项目/工作区/会话只读扫描；经 `internal/rosqlite` 以 immutable 只读视图（叠加已提交 WAL）打开，不写 provider 目录 |
| 8 | `internal/observer` | 已绑定外部会话只读观察、进展状态同步与多轮历史读取；只读 SQLite 经 `internal/rosqlite`（叠加已提交 WAL） |
| 9 | `internal/telemetry` | 四家显式压缩与上下文遥测只读 Provider、后台聚合与缓存（共享 `internal/pollcache` 轮询缓存引擎） |
| 10 | `internal/quota` | 四家只读额度 Provider（Antigravity / Codex / DeepSeek 余额 / MiniMax 双窗口）与后台缓存（共享 `internal/pollcache` 轮询缓存引擎） |
| 11 | `internal/apns` | stdlib-only APNs 脱敏推送（ES256 JWT、队列、无效 token 清理） |
| 12 | `internal/uds` | 私有 UDS 服务端、目录/实例锁/运行标记与连接管理 |
| 13 | `internal/archguard` | 架构边界、依赖面、INV-1 中立性、protocol 纯净/observer 只读/rosqlite 唯一入口/pollcache 叶包守卫、脱敏红线与签名/依赖基线机械守卫测试 |
| 14 | `internal/engine` | 四家引擎（`agy`/`codex`/`dsh`/`mcode`）唯一静态能力与别名表：规范 id、别名、展示名、工具名、hint keys、执行/额度/遥测/发现/观察能力与模型/推理/图片/续接/stream JSON/附加目录能力；stdlib-only 零依赖叶包，Go 与 Swift `EngineRegistry` 逐字段镜像，但两侧各靠手工冻结表断言，当前无跨语言共享夹具或机械一致性守卫 |
| 15 | `internal/rosqlite` | 唯一只读 SQLite 打开器 `OpenImmutable`：DSN 保留 `mode=ro&immutable=1` 并限制单连接；通过进程级单例只读叠加 VFS 以零污染方式读取已提交 WAL 帧；只暴露该方法，discovery 与 observer 共用，不可写、不可自定义 DSN 或换驱动 |
| 16 | `internal/pollcache` | quota 与 telemetry 共用的后台轮询缓存引擎：`Provider[T]`/`Rules[T]`/`Cache[T]` 负责槽位代际失效、TTL/刷新周期、stale 回退与 `Reconfigure`；`Snapshot` 永不触发 Provider，stdlib-only 叶包 |

补充：`internal/uds/client` 供 `pigeond admin` 与 `pigeond mcp` 连接本机 UDS，仅导入
`protocol`（不依赖 store/core/adapter）；
`cmd/pigeond` 组合上述包并承载 `serve` / `mcp` / `admin` 三个子命令。

## 2. SQLite schema v6 全表（15 张业务表）

`PRAGMA user_version = 6`。v1 基线 DDL 不改写；v2 增加 `pairings`；v3 增加
`role_profiles` 与索引；v4 仅新增 `workspace_bindings`；v5 仅用 `ALTER TABLE` 为
`role_profiles` 增加默认执行配置三列；v6 仅用 `ALTER TABLE` 为 `role_profiles` 增加
`default_session_mode` 一列，不新增表也不改写历史 DDL。SQLite 自带的 `sqlite_sequence`
不属于业务表。

| # | 表 | 关键列 / 约束 | 职责 |
|---:|---|---|---|
| 1 | `control_state` | `singleton=1`, `stream_id`, `epoch>=1`, `stopped∈{0,1}`, `rev>=1` | 全局单例行：事件流标识、代次、持久化急停位 |
| 2 | `missions` | `id PK`, `title`, `workspace_key`, `template_ref`, `ledger_rev`, `state`（`active`/`archived`）, `rev`, `created_at`, `updated_at` | 议题（大主题） |
| 3 | `ledger_entries` | `mission_id`, `n`, `kind`, `item_key`, `body_json`, `source_ref`, `authority`, `supersedes_n`, `actor_id`, `created_at`；`PK(mission_id,n)` | 追加修订的活账本 |
| 4 | `runs` | `id PK`, `mission_id`, `policy_ref`, `scope_ref`, `baseline_ref`, `epoch`, `limits_json`, `turns`, `handoffs`, `attempts`, `active_ms`, `state`, `rev`, `created_at` | 一次人类授权的工作链与预算 |
| 5 | `sessions` | `id PK`, `mission_id`, `slot`, `generation`, `active`, `actor_id`, `binding_ref`, `native_ref`, `state`, `run_id`, `active_turn_id`, `rev`, `updated_at`；`U(mission_id,slot,generation)` | 角色会话代次与单回合串行锁 |
| 6 | `messages` | `id PK`, `mission_id`, `run_id`, `session_id`, `turn_id`, `author_id`, `kind`, `body_json`, `entity_ref`, `reply_to`, `op_id`, `created_at` | 议题正文、审批卡/产物卡/派发锚点（只追加） |
| 7 | `artifacts` | `id PK`, `mission_id`, `digest`, `bytes`, `media_type`, `object_key`, `source_path`, `baseline_ref`, `created_at`；`U(mission_id,digest)` | Hub 私有只读对象元数据（含上传图片） |
| 8 | `gates` | `id PK`, `mission_id`, `run_id`, `owner_session`, `turn_id`, `kind`, `intent_key`, `subject_hash`, `payload_json`, `state∈{pending_human,approved,rejected,expired,invalidated,consumed}`, `expires_at`, `decider_id`, `decision_json`, `consumed_op`, `rev`, `created_at`, `updated_at` | 人类门禁与裁决（含单次提权、跨角色派发提案） |
| 9 | `operations` | `id PK`, `principal_id`, `msg_id`, `request_hash`, `kind`, `parent_id`, `run_id`, `session_id`, `turn_id`, `depth`, `epoch`, `payload_json`, `result_json`, `state`, `attempt`, `native_ref`, `rev`, `created_at`, `updated_at`；`U(principal_id,msg_id)` | 全系统幂等回执 / 待处理操作 |
| 10 | `events` | `seq INTEGER PRIMARY KEY AUTOINCREMENT`, `mission_id`, `kind`, `entity_ref`, `entity_rev`, `op_id`, `projection_json`, `at` | 全局有序、只追加的事件流（双端游标） |
| 11 | `leases` | `workspace_key PK`, `fence`, `owner_session`, `turn_id`, `epoch`, `expires_at`, `state`, `rev` | 按工作区键的单写租约；fence 只增不减 |
| 12 | `devices` | `id PK`, `name`, `platform`, `token_hash UNIQUE`, `apns_token`, `revoked_at`, `last_seen_at` | 已配对设备；只存 Bearer 的 SHA-256，不存明文 |
| 13 | `pairings` | `code_hash PK`, `expires_at`, `name`, `platform`, `used_at`, `created_at` | 一次性、短时配对码的 SHA-256 |
| 14 | `role_profiles` | `slot PK`, `display_name`, `description`, `color_token`, `provider_kind`, `default_model`, `default_reasoning_effort`, `default_permission∈{'',readonly,workspace,elevated_once}`, `default_session_mode∈{'',resume,new}`, `sort_order`, `enabled`, `rev`, `created_at`, `updated_at` | 动态角色（展示名、色标、绑定引擎/额度源、系统默认执行配置、排序） |
| 15 | `workspace_bindings` | `workspace_key PK`, `primary_path`, `extra_paths_json`, `provider_hints_json`, `default_permission∈{readonly,workspace}`, `rev`, `created_at`, `updated_at` | 议题工作区目录绑定；仅在本地数据库与已鉴权控制面可见 |

关键部分唯一索引与约束：

- `ux_sessions_active_slot`：`sessions(mission_id, slot) WHERE active=1` — 同一议题同槽至多 1 条活跃代。
- `ux_sessions_native`：`sessions(actor_id, native_ref) WHERE native_ref<>''`。
- `ux_ledger_supersedes`、`ux_gates_open_intent`（未结门 `intent_key` 唯一）、
  `ux_gates_consumed_op`（同一消费操作唯一）。
- 另见 `ix_missions_workspace`、`ix_ledger_item`、`ix_runs_mission`、`ix_sessions_run`、
  `ix_messages_mission_time`、`ix_artifacts_mission_time`、`ix_gates_mission_state`、
  `ix_gates_owner_session`、`ix_operations_run_turn`、`ix_operations_run_kind`、
  `ix_events_mission_seq`、`ix_events_entity`、`ix_pairings_expires`、`ix_role_profiles_order`。
- `role_profiles` 首次种子只在“角色表为空且历史上从未出现 `role.upserted` / `role.deleted`”
  时写入，删空后重启不会复活。
- schema v5 从 v4 升级时保留全部历史表与行数据；三个新列默认空字符串，已有角色因此继续
  沿用原引擎/工作区默认，不需要数据回填。
- schema v6 从 v5 升级时通过 `sqliteTableHasColumn` 判重后执行 `ALTER TABLE`，保留全部
  历史表与行数据；`default_session_mode` 默认空字符串（跟随系统默认，优先续接），重复
  重放迁移幂等。
- `workspace_bindings` 的路径只在服务端用于发现、派发和只读预览；不会进入推送载荷或公开卡片。

## 3. HTTP / WebSocket API 全路由（20 条）

所有 `/v0/*` 走 `Authorization: Bearer <device-token>`，**唯一例外**是
`POST /v0/pair/complete`。错误统一为 `{v, status:"error", error:{code,message,retryable}}`，
按 `code` 映射 HTTP 4xx/5xx。

| 方法与路径 | 输入（query / body） | 返回与语义 |
|---|---|---|
| `GET /v0/snapshot` | 无 | 单读事务的 `Snapshot`：`stream_id`、`high_water`、`generated_at`、`control`、全部 `missions`、**active** `sessions`、未结 `gates`、全部 `roles`、全部 `workspace_bindings` |
| `GET /v0/events` | `after`（非负，默认 0）；`limit` 1–1000，默认 200 | `EventsBatch`；按全局 `seq` 只读补读 |
| `GET /v0/events/ws` | `after`；WebSocket 升级 | 文本帧 `hello` → 回放 `events` → 实时 `events`；每 15 秒 `heartbeat`；连接被撤销或设备失活即断 |
| `GET /v0/missions/{id}/messages` | `limit` 1–500，默认 100 | `MessageList`：最新 `limit` 条按时间顺序返回；`has_more`、事务内 `high_water`；gate body 以当前 gate 行为准；剔除 `staged_path` |
| `GET /v0/missions/{id}/telemetry` | 无 | `MissionTelemetryList`：只采样该议题活动会话对应的原生会话，包含状态、上下文占比、压缩次数与健康等级；不回退全局缓存 |
| `POST /v0/missions/{id}/sync-external` | 无 body | 立即只读同步该议题已绑定外部会话的最新完成回复，返回 `{ok,synced}`；重复调用同一回合不重复发布 |
| `GET /v0/missions/{id}/sessions/{slot}/history` | `limit` 1–100，默认 40 | `SessionHistoryList`：按时间顺序返回最近多轮用户/助手消息，`has_more`、`total_items`、`provider`、`native_ref`；单条内容截断到 16 KiB |
| `GET /v0/missions/{id}/files` | `path`（必填，相对主目录或已在工作区根内的绝对路径）；`start_line`/`end_line` 可选 | `WorkspaceFilePreview`：只读预览工作区根目录内的常规文本文件；按扩展名返回 `markdown`/`code`/`text` 与语言，最多 128 KiB，`truncated`/`total_lines`/`bytes`/`modified_at`；越界/敏感名/二进制有明确中文错误 |
| `GET /v0/workspaces/{key}/sessions` | 无 | `WorkspaceSessionList`：四家本地会话只读发现结果（短引用、标题、更新时间、来源、是否可续接），不返回路径或正文 |
| `GET /v0/discovery/projects` | 无 | `DiscoveredProjectList`：合并四家本地已有项目/工作区，含 `display_name`、`suggested_workspace_key`、`primary_path`、`providers`、`session_count`、`provider_hints`、是否已绑定 |
| `GET /v0/engines/catalog` | `refresh=1|true|yes` 可选 | `EngineCatalog`：四家只读模型/推理/图片能力与模型选项；默认 5 分钟内存缓存，支持后台预热与强制刷新 |
| `GET /v0/artifacts/{id}` | `max_bytes` 正整数，默认 256 KiB，上限 1 MiB | `ArtifactPreview`：只对 `text/*` / JSON / diff 开文本预览；全对象复算 SHA-256；不返回本机路径；超限置 `truncated` |
| `GET /v0/artifacts/{id}/raw` | 无 | 只允许 image/png、image/jpeg、image/webp、image/heic；校验对象大小与 SHA-256/类型魔数后返回图片字节，设置正确 `Content-Type` |
| `POST /v0/missions/{id}/attachments` | 原始图片字节；`Content-Type` 为上述图片类型；单张 ≤10 MiB | `UploadedAttachment{id,media_type,bytes,digest}`；图片以内容寻址对象存入私有对象区并登记为议题内产物；不入库原始路径 |
| `GET /v0/quotas` | 无 | `QuotaList`：四家 Provider 的只读内存缓存；**永不阻塞**，不触发 Provider；状态 `ok|stale|unavailable|unconfigured`，窗口为剩余百分比，DeepSeek 为余额+币种 |
| `GET /v0/telemetry` | 可选 `workspace_key` | 无参数返回全局 `TelemetryList`；带 `workspace_key` 返回 `ScopedTelemetryList`，优先该工作区相关会话，否则显式标注 `fallback_reason` 回退全局缓存 |
| `POST /v0/commands` | `DeviceCommand`（14 个动作） | 统一变更入口；`CommandResponse{v,msg_id,status,result,event_seq,replay}`；`msg_id` 按设备 principal 幂等 |
| `POST /v0/devices/apns` | `{apns_token}`（可空以清空） | 只更新**当前鉴权设备自己**的 APNs token，禁止指定其它 device id；返回更新后的 `DeviceView` |
| `POST /v0/stop` | 可选 `{reason,msg_id}` | 独立优先入口；`stopped=true, epoch++, rev++`，作废未决 gate、使租约失效、吊销全部内存能力令牌；重复调用幂等 |
| `POST /v0/pair/complete` | `{code,name,platform}` | **唯一不鉴权**路由：消费一次性配对码，返回 `{v,device,token}`；明文设备 token 只在这里出现一次 |

WebSocket 帧只有三类：`hello`（新连接的游标与高水位）、`events`（回放/实时事件页）、
`heartbeat`（高水位与时间）。事件不推完整快照；客户端按事件归并，遇到不认识的变更再拉快照。

### 3.1 工作区文件预览安全边界（Wave 5e）

- 目标议题必须存在且其 `workspace_key` 已绑定 `workspace_bindings`；允许根是 `primary_path`
  与全部 `extra_paths`，根目录先 `filepath.Clean` + `filepath.EvalSymlinks` 校验为真实目录。
- 相对路径只相对于主目录解析；绝对路径允许命中任一允许根。目标路径先 `Clean`，再做
  `EvalSymlinks`，然后以 `filepath.Rel` 严格确认真实物理路径位于某个允许根内；`../`
  越界与符号链接逃逸返回 `DENIED`。
- 敏感文件名黑名单（对请求路径与解析后的真实路径都检查）返回 `DENIED` 与固定中文说明：
  `.env`/`.env.*`、`*.p8`/`*.pem`/`*.key`/`*.p12`/`*.pfx`/`*.jks`/`*.keystore`、
  `.credentials*`、`*secret*`、`.git/config`、`id_rsa*`/`id_ed25519*`/`id_dsa*`/`id_ecdsa*`、
  `.ssh`/`.aws`/`.gnupg`、`.git-credentials`/`.netrc`/`.npmrc`/`.pypirc`/`auth.json` 等。
- 只允许常规文件；流式读取整文件校验 NUL 字节与 UTF-8 合法性，命中即返回 `INVALID_ARGUMENT`
  与「暂仅支持预览文本、Markdown 与代码文件」。
- 返回内容最多 128 KiB，按 UTF-8 rune 边界截断并置 `truncated: true`；`total_lines` 与
  `bytes` 仍反映完整文件，`modified_at` 为 RFC3339 UTC。响应只含相对命中根的
  `relative_path` 与文件名，不暴露宿主机父级绝对路径。

## 4. `POST /v0/commands` 全部动作（14 个）

公共信封 `DeviceCommand` 字段包含：`msg_id`、`action`、`expected_rev`、`mission_id`、`title`、
`workspace_key`、`template_ref`、`text`、`gate_id`、`slot`、`objective_ref`、`expected_epoch`、
`subject`、`decision`、`reply_text`、`selected_option`、`display_name`、`description`、
`color_token`、`provider_kind`、`sort_order`、`enabled`、`permission_tier`、`native_ref`、
`model`、`reasoning_effort`、`attachment_ids`、`workspace_primary_path`、
`workspace_extra_paths`、`workspace_provider_hints`、`workspace_default_permission`、
`default_model`、`default_reasoning_effort`、`default_permission`、`default_session_mode`。
所有动作在全局急停时返回 `STOPPED`（`rearm` 除外）；幂等键是 `("device:"+deviceID, msg_id)`：
同请求回放 `replay=true`，同 `msg_id` 异请求返回 `ID_CONFLICT`。

| 动作 | 关键输入 | `expected_rev` | 效果 |
|---|---|---|---|
| `create_mission` | `title`, `workspace_key`, 可选 `template_ref`（空则 `core/0.1`） | 必须为 0 | 创建议题并写 `mission.created` |
| `rename_mission` | `mission_id`, `title` | 当前 `missions.rev` | 修改议题名并写事件；归档议题拒绝 |
| `post` | `mission_id`, `text`（≤32 KiB） | 当前 `missions.rev` | 追加人类消息 `chat.human`；archived 议题返回 `DENIED` |
| `dispatch` | `mission_id`, 可选 `slot`（默认 `executor`）、`text`（≤32 KiB）、`permission_tier`（默认 `readonly`）、`provider_kind`、`native_ref`、`model`（≤256）、`reasoning_effort`（≤64）、最多 4 个 `attachment_ids`；可选携带未保存的 workspace 字段 | `missions.rev` | 校验工作区绑定/附件/角色引擎后建 run、queued 操作与 `command.dispatch` 消息，并交给进程内 adapter 执行；`readonly` 不取写租约，`workspace` 取写租约，`elevated_once` 先建 `risk` 审批卡，批准且消费后只执行一次；仅图片无文本时自动补「请查看附图」 |
| `decide` | `gate_id`, `subject`, `decision`（`approve`/`reject`）, 可选 `reply_text`/`selected_option` | 当前 `gates.rev` | 校验 subject、门状态与并发；批准单次提权或跨角色派发提案时同事务消费 gate 并只触发一次执行；已结门不可覆盖 |
| `rearm` | `expected_epoch`（必填，当前 epoch） | 当前 `control_state.rev` | 显式清 `stopped` 并写 `control.rearmed`；**不复活**旧 gate / lease / capability token |
| `archive_mission` | `mission_id` | 当前 `missions.rev` | `state=archived`；作废未决 gate、结束活动 session、释放租约；提交后吊销该议题能力令牌；历史与只读预览仍可用，写操作被拒 |
| `delete_mission` | `mission_id` | 当前 `missions.rev` | 永久删除议题及其 Pigeon 记录（gates/messages/artifacts/sessions/runs/ledger_entries/missions）；保留全局事件与幂等回执；提交后仅删除该议题独占产物对象；不可恢复 |
| `upsert_role` | `slot`, `display_name`（≤64）, `description`（≤240）, `color_token`（7 色之一）, `provider_kind`（空或 ≤32 合规代号）, 可选 `default_model`（空或安全引用 ≤256 字节）、`default_reasoning_effort`（空或安全引用 ≤64 字节）、`default_permission`（空/`readonly`/`workspace`/`elevated_once`）、`default_session_mode`（空/`resume`/`new`）、`sort_order`/`enabled` | 新角色 0；已存在为当前 `role_profiles.rev` | 规范化并校验后写入 `role_profiles`；写 `role.upserted`（投影含四个默认字段）；提交后触发热重建额度与遥测 Provider |
| `delete_role` | `slot` | 当前 `role_profiles.rev` | 只删 `role_profiles` 行；历史消息/会话不动；写 `role.deleted`；触发热重建 |
| `upsert_workspace` | `workspace_key`, `workspace_primary_path`（必填，存在目录的绝对路径）, 可选 `workspace_extra_paths`, `workspace_provider_hints`, `workspace_default_permission` | 新建 0；更新当前 `workspace_bindings.rev` | 校验目录存在且为绝对路径，写 `workspace.upserted`；不改动目录内容 |
| `delete_workspace` | `workspace_key` | 当前 `workspace_bindings.rev` | 只删除 Pigeon 中的绑定行并写 `workspace.deleted`；不触碰项目文件或原始会话 |
| `bind_session` | `mission_id`, `slot`, `native_ref`（不含路径分隔符） | 当前 `missions.rev` | 把已发现的本地会话挂到该角色：结束旧活动会话、复用/新建 session，写 `session.attached`；不派发、不启动进程 |
| `unbind_session` | `mission_id`, `slot` | 当前 `missions.rev` | 结束该角色活动会话，写 `session.detached`；下次派发默认开新会话 |

归档/删除的细节：

- 归档事务在同一事务内：把 mission 置 `archived` → 作废该议题未决 gate → 结束 active session →
  释放 owner 为该议题 session 的 lease → 追加 `mission.archived` 事件；能力令牌吊销发生在**事务提交后**。
- `delete_mission` 先 `ReleaseMissionLeases`，再按外键顺序删
  `gates → messages → artifacts → sessions → runs → ledger_entries → missions`；
  只有其他议题不引用的 `object_key` 才在提交后尝试删除（严格校验单路径组件、在 `ObjectsDir` 内、
  只接受普通文件）。
- 当前**没有** `unarchive` / `restore_mission` 动作，也没有 `refresh` 动作。

## 5. 上行 4 个 MCP 工具与 Admin 子命令

`pigeond mcp --socket <path>` 从 `PIGEON_TOKEN` 读取短时 Capability Token；不打开 SQLite、
不监听网络、不读 quota/device 令牌库，只经 UDS 把原始参数转发给 Hub；stdout 只写 MCP 协议。

每个工具共用 `Envelope` 的必填字段：`v`、`msg_id`、`mission_id`、`run_id`、`session_id`、
`generation`（整数 ≥1）、`turn_id`、`caused_by`、`body`。

| 工具 | `body` | 语义 / 边界 |
|---|---|---|
| `report` | `kind=progress {phase,text}` / `artifact {staged_path,digest,media_type,size?}` / `ready {pack_digest,scope_ref,next_ref}` / `done {outcome,artifact_ids[]}` | 进度、只读产物登记（脱离事务安全复制 + SHA-256 校验）、报告就绪、自报完成；**自报 `done` 永不关闭人类门**。Wave 7e 起服务端把 `done` 归一化写入 `outcome_status="done"`、`origin="mcp_report"`（不写 `truncated`），调用方无需传结构化字段 |
| `ask_human` | `kind=question|plan|scope_change|risk`、`question`、`options[]?`、`proposal_ref?`、`reason?`、`wait_ms`（0–20000） | 建/复用未结 gate，把会话置 `WAITING_HUMAN`；有限等待后返回 `pending` 不是错误、也不是同意 |
| `gate_wait` | `gate_id`（必填）、`wait_ms`（0–20000） | 只读有界长轮询，返回门当前 state/rev/reply 等；超时 `pending` |
| `handoff` | `target_slot`、`objective_ref`、`artifact_ids[]`、`acceptance_ref`、`session_mode=new|resume`；新式提案还可带 `prompt`、`permission_tier`、`native_ref` | 记录交接提议；做根预算、门禁与折返保护；携带 `prompt` 时只创建需人工批准的跨角色派发审批卡，批准后消费一次才交给执行器；**不是自动执行** |

Capability Token 由 `pigeond admin attach-observe` 签发（默认 300 秒，`--ttl-seconds` 1–3600），
绑定 mission / run / session / generation / slot / epoch；Hub 只在内存保存哈希，不写入
`operations` / 事件 / 交接包。全局急停会吊销全部内存令牌；归档/删除议题会吊销该议题令牌。

`pigeond admin` 子命令全集（14 个业务子命令 + `help`）：`create-mission`、`create-run`、
`attach-observe`、`pair`、`devices`、`revoke-device`、`delete-device`、
`prune-revoked-devices`、`update-device-apns`、`decide`、`stop`、`rearm`、`report`、`reload`。
其中 `report` 是本机运维向议题追加一条角色报告：按 `--mission-id`
或 `--workspace-key` 选择目标（后者取最近更新的活跃未归档议题），`--slot` 默认 `executor`，
`--status` 支持 `done|progress|failed`（默认 `done`），`--summary` / `--summary-file` 上限
8000 字节；不伪造 session/run，并复用与正常报告一致的中性推送钩子（仅 `done`/`failed` 摘要事件）。
Wave 7e 起 `done`/`failed` 报告写入 `origin="admin_report"` 与对应的
`outcome_status="done"`/`"failed"`（不写 `truncated`）。
`reload` 只通过私有 UDS 向运行中的 `pigeond` 请求排空重启并打印 JSON 结果：停止接收新派发
（新派发失败码 `RELOADING`），等待在途执行结束，400ms 缓冲后干净退出且不改写
`control_state.stopped`；LaunchAgent `KeepAlive=true` 随后拉起替换后的二进制。
`delete-device` 只删除一条 `revoked_at > 0` 的已撤销设备行，活跃设备返回 `CONFLICT`、
不存在返回 `NOT_FOUND`；`prune-revoked-devices` 只清空全部已撤销设备行，完整保留活跃设备
与历史消息、操作记录。两者都只通过本机私有 UDS 的 `pigeond admin` 执行，不新增远程 HTTP
路由。

## 6. 双端客户端与 PigeonKit 模块清单

`apple/Packages/PigeonKit`（Swift tools 5.9，`.macOS(.v14)` / `.iOS(.v17)`）零第三方包：

### 6.1 模块职责

| 目录 | 文件 | 职责 |
|---|---|---|
| `Models/` | `JSONValue.swift`、`MessageSemantics.swift`、`PigeonModels.swift`、`PigeonWSFrame.swift` | 冻结协议模型（含 `WorkspaceFilePreview`、`WorkspaceBinding`、`EngineCatalog`、`SessionHistoryList`、图片附件回执）与消息语义解析；Wave 7e 起 `ReportDoneBody` 支持可选 `outcome_status`/`origin`/`truncated` 及结构化失败/外部同步/截断判定 |
| `State/` | `ComposerIntent.swift`、`ComposerRouting.swift`、`ConnectionCoordinator.swift`、`EngineRegistry.swift`、`HumanPresentation.swift`、`MarkdownDocument.swift`、`MissionRefreshCoordinator.swift`、`PigeonReducer.swift`、`PigeonStore.swift`、`QuotaPresentation.swift` | 事件归并器、`@MainActor` Store 门面（含外观偏好与配对代际状态）、`@角色` 解析与输入栏路由、点击时冻结的不可变发送意图与修订号、引擎能力/别名静态表、Markdown 纯解析与有界缓存（块解析 256 项 / 行内 2048 项，各 8 MB 上限）、连接状态/时间戳去重协调、快照/消息刷新代际与序号仲裁、人类化文案与额度状态映射 |
| `Transport/` | `NetworkPathMonitor.swift`、`PigeonHTTPClient.swift`、`PigeonWSClient.swift` | 系统网络路径监听（Wi-Fi / 蜂窝 / VPN 变化）、可重置连接池与幂等重试的鉴权 HTTP 客户端（含 `fetchWorkspaceFile`、图片上传、同步/历史/目录读取）与带 35 秒心跳看门狗的 WebSocket 流 |
| `Storage/` | `ConnectionProfileStore.swift`、`LocalPairingAdmin.swift`、`TokenStore.swift` | 非秘密连接元数据与外观偏好（UserDefaults）、本机配对管理模型/解析器与仅 macOS 的 `pigeond admin` 客户端（明文配对码只在内存/剪贴板）、Keychain Bearer Token（`ThisDeviceOnly`、按 Bundle ID 派生 service） |
| `UI/` | `ArtifactPreviewSheet.swift`、`BindSessionSheet.swift`、`Components.swift`、`DispatchSheet.swift`、`GateCardView.swift`、`HandoffDispatchGateCardView.swift`、`MarkdownMessageView.swift`、`MessageRowView.swift`、`MissionChatView.swift`、`MissionComposerView.swift`、`MissionHeaderView.swift`、`MissionListView.swift`、`MissionTelemetryPopover.swift`、`MissionTimelineView.swift`、`PairingConnectionView.swift`、`PigeonRootView.swift`、`QuotaView.swift`、`RoleManagementView.swift`、`SessionHistorySheet.swift`、`WorkspaceBindingView.swift`、`WorkspaceFilePreviewSheet.swift` | 共享 SwiftUI 界面：议题页装配、Header/Timeline/MessageRow/Composer/TelemetryPopover 分片（消息行仅消费不可变展示模型，不逐行观察 Store）、Markdown 视图（纯文档模型已移至 `State/MarkdownDocument.swift`）、工作区绑定/发现、会话绑定与多轮历史、审批卡、产物/图片/文件预览、模型与推理胶囊、角色与额度管理、三端导航、设置页、外观切换 |
| `Tests/PigeonKitTests/` | 测试与支撑文件（含 `ComposerIntentTests.swift`、`ComposerIsolationTests.swift`、`ConnectionCoordinatorTests.swift`、`EngineRegistryTests.swift`、`MarkdownMessageTests.swift`、`MarkdownPerformanceTests.swift`、`MessageBodyCollapsePolicyTests.swift`、`MessageRowDisplayModelTests.swift`、`MissionChatEquatableTests.swift`、`MissionChatScrollTests.swift`、`MissionChatViewTests.swift`、`MissionRefreshCoordinatorTests.swift`、`NetworkResilienceTests.swift`、`LocalPairingAdminTests.swift`、`WorkspaceDispatchTests.swift`、`ContractFixturesTests.swift`） | 协议解码与共享 `report.done` 契约夹具、归并器、Store、集成、遥测/额度、Markdown/链接解析与缓存性能、代码高亮、工作区派发、本机配对管理、外观偏好与客户端网络韧性（HTTP 重试、WS 看门狗、切网重连和错误生命周期）；Wave 7 新增引擎能力表、输入意图、连接/刷新协调器、消息展示模型与聊天分片/滚动测试；Wave 7f 追加长消息折叠、视图等值、配对代际隔离与 Markdown 性能测试 |

### 6.2 双端能力

| 能力 | 已实现 |
|---|---|
| 配对与凭据 | 一次性配对码 → `POST /v0/pair/complete`；Bearer 存 Keychain，不同步 iCloud；任何 401 清除令牌并回配对页 |
| Mac 本机配对管理 | Mac 客户端「设置」→「设备配对管理（本机）」仅在本机检测到 `pigeond` 与私有 socket 时显示「添加其他设备（本机签发配对码）」与「已配对设备」卡片；已配对设备主列表仅展示活跃设备，已撤销记录默认折叠并支持单条删除与一键清空（仅限已撤销记录）；终端 `scripts/pigeon-pair.sh` 默认签发 180 秒 `ios` 码，支持 `--list` / `--revoke` / `--delete` / `--prune-revoked`；明文码只在内存/剪贴板，过期或离开页面清空 |
| 外观与暗黑模式 | 共享「设置」页提供「跟随系统 / 浅色 / 暗黑」分段选择；Mac / iPad / iPhone 立即生效，保存到本机 UserDefaults，重启或重新配对后保留 |
| 同步 | 启动按 `snapshot → 每议题 messages → WS after=cursor`；回前台或断线恢复先 `GET /v0/events?after=` 补读；离线禁止排队写 |
| 弱网自愈（Wave 6a） | `NetworkPathMonitor.swift` 监听系统网络路径并区分接口签名（含 `wifi` / `cellular` / `wiredEthernet` / `other` 及接口名）；切网时立即重置 HTTP/WS 连接，恢复后经防抖零等待重连。HTTP 对瞬时断链的 GET 与幂等 POST（含 `msg_id` 命令/急停、APNs、外部同步、附件）自动重试最多 2 次且保持同一请求，`pair/complete`、401、4xx/5xx、取消与解码错误绝不重试；WS 35 秒未收到任意消息/心跳即中止半开连接并报传输错误。传输类命令报错自动触发后台重连，同步成功后仅清除网络报错、保留业务报错；离线横幅支持「重试」，错误条支持关闭与 `clearCommandError()` |
| 工作区与发现 | 「项目工作区绑定」可选择四家已发现项目自动带入，也可手动填写主目录/附加目录；macOS 支持文件夹选择器，iOS 手输 Mac 绝对路径；绑定 `workspace_default_permission` 与 `provider_hints` |
| 议题与角色 | 按 `workspace_key` 分组；动态角色管理（名称/描述/色标/引擎/排序/启停/删除，以及系统默认模型/推理层级/授权档位/默认会话续接）；四家引擎在角色管理中统一展示，推理控件在不支持档位或模型无档位时给出只读说明；顶部角色状态与急停按钮；归档/删除 |
| 输入栏 | 议题备忘（不唤醒 AI）与 `@角色` 派发；会话模式、权限档位、模型与推理强度胶囊随角色与目录动态显示；每个议题按 `(missionID, slot)` 记住最近选择，未设置时沿用角色系统默认值（会话模式再回退系统默认续接）；图片最多 4 张（相册/文件/剪贴板/拖拽） |
| 审批与派发 | 普通门禁、单次提权风险卡、跨角色派发审批卡；批准/拒绝/补充回复；服务端回执与事件为权威；已结门禁用 |
| Markdown | 标题、引用、嵌套列表、表格、代码块；`markdown`/`md` 围栏代码块可渲染/原文切换并限制嵌套深度；长报告在解析前按 `MessageBodyCollapsePolicy` 折叠为预览，展开后渲染全文，复制与转派始终使用完整原文；代码块复制/「转派给…」；内联 `file://` 链接交给预览 |
| 工作区文件预览 | `WorkspaceFileLinkParser` 解析 `file://`、百分号中文路径与 `#L123`/`#L123-L145`/`#L123-145`；`WorkspaceFilePreviewSheet` 按 kind 渲染 Markdown（渲染/原文切换、嵌套文件链接继续跳转、代码块转派后关闭并填输入栏）、代码（行号 + 零依赖 Swift 着色 + 横向滚动 + 自动滚动到行号锚点 + 区间底色高亮）、文本（等宽 + 行号 + 复制）；截断提示 128 KiB；服务端中文错误直出 |
| 外部会话 | 「关联或新建会话」按工作区发现四家会话并 `bind_session`；顶部角色胶囊可看当前会话健康度；菜单「同步各角色最新进展」；多轮历史 sheet 支持加载更早记录与代码块转派 |
| 全局额度 | 四家卡片与人类化状态；MiniMax 显示 5 小时/每周窗口，DeepSeek 显示账户余额与币种；`unconfigured` 显示「暂未接入」，`stale` 显示缓存状态；不伪造数值 |
| 议题生命周期 | 归档只读留史；删除清 Pigeon 数据与独占产物；归档组可展开；删除后三端移除该议题 |
| 锁屏推送 | 通知权限 → 注册 APNs → `POST /v0/devices/apns` 只更新本设备；前台也展示；点击按 `mission_id` 跳议题并补读 |
| 导航 | 共享 `PigeonRootView`：macOS 始终使用 `SidebarShellView`；iPad `horizontalSizeClass == .regular` 共用同一 `SidebarShellView`（`NavigationSplitView` + `.balanced`），紧凑宽度与 iPhone 使用 `PhoneShellView` 三 Tab（议题 / 额度 / 设置）。侧栏按 `workspace_key` 分组活跃议题与已归档折叠组，工具栏「+」为「新建议题」；「全局」固定为全局额度 / 工作区 / 角色管理 / 设置；进入议题隐藏 iPhone Tab 栏 |

## 7. 四家额度、遥测、发现与执行的当前实现

### 7.1 全局额度（只读、非阻塞缓存）

角色表是额度卡唯一来源，按 `sort_order` 遍历启用角色：

| `provider_kind`（含别名） | Provider | 数据来源与诚实边界 |
|---|---|---|
| `agy` | `quota.NewAgyProvider` | 运行 `agy usage --json`（可选 `--agy-proxy` 仅注入该子进程）；解析分组/bucket 与响应 TSV；无数据/失败保留旧缓存并标 `stale`/`unavailable` |
| `codex` | `quota.NewCodexProvider` | 只读扫描最新 `.codex/sessions/**/rollout-*.jsonl` 的 `event_msg/token_count.rate_limits`；`--codex-sessions-dir` 可改根目录 |
| `dsf` / `dsh` / `deepseek` | `quota.NewDeepSeekProvider` | 读取 `~/.dsh/.credentials.yaml` 顶层的 `refs.DEEPSEEK_API_KEY` 引用，请求官方 `/user/balance`；返回余额与币种（CNY 优先）；文件缺失/解析不到密钥时为 `unconfigured`，请求失败为 `unavailable`，不记录密钥、不回退其它来源 |
| `m4` / `mcode` / `minimax` | `quota.NewMiniMaxProvider` | 读取 `~/.minimax/auth/prod/{cn,global}/mcode-public/auth.json` 中最新的有效 OAuth 记录，请求官方 `coding_plan/remains`；返回 `5h` 与 `weekly` 两个剩余百分比窗口及重置时间；CN 优先、缺省回退 global；令牌缺失为 `unconfigured`，过期/失败为 `unavailable` |
| 空 / `none` | 不创建卡片 | 不占额度卡 |
| 其他未知代号 | `quota.EmptyProvider` | 诚实 `unconfigured`，不借用其它账号数据 |

聚合器默认后台每 30 秒刷新，缓存 TTL 60 秒，单次超时 15 秒；`GET /v0/quotas` 只读内存
缓存，刷新失败保留旧数据并置 `stale`；状态只有
`ok | stale | unavailable | unconfigured`。`upsert_role`/`delete_role` 通过热重建钩子保留
未变 `(slot, providerName)` 的缓存并刷新新增/换绑角色。

### 7.2 遥测与上下文健康

- 四家只读 Provider 分别读取：Antigravity brain 日志中的 `CHECKPOINT` 与 usage/contextWindow；
  Codex rollout 的显式 `compacted`、token usage 与 `model_context_window`；DSF
  `session.v4.jsonl.zstd`（经 `zstd -dc` 流式读取，不落临时文件）的 `compaction/*`、usage
  与 `contextWindow`；MiniMax `messages.jsonl` 的 `role=compactionSummary`、`message.usage`、
  `tokensBefore` 与配置文件里的上下文窗口。缺失/格式漂移时诚实返回不可用，不靠骤降猜测。
- `internal/telemetry.Aggregator` 后台刷新、纯内存缓存；`GET /v0/telemetry` 全局或按
  `workspace_key` 隔离；`GET /v0/missions/{id}/telemetry` 只按当前议题活动会话精确采样。
- 健康分档（`healthy` / `attention` / `recommended` / `unknown`）综合压缩次数与上下文占用，
  只是提醒，**不会自动重启、切换或终止会话**。

### 7.3 四家项目/会话发现

- `internal/discovery` 只读扫描四家本地存储（Antigravity 项目 JSON / conversation_summaries
  SQLite、Codex state SQLite / sessions 索引、DSF SQLite 与会话目录、MiniMax
  runtime-state SQLite / 会话目录），按真实目录 canonical 路径与 `provider_hints` 合并；
  `GET /v0/discovery/projects` 返回可选项目，`GET /v0/workspaces/{key}/sessions` 返回某绑定
  工作区的可挂载会话。缺失的存储贡献空结果，不阻塞其它来源。
- 自动发现默认跳过未显式绑定的 `Documents`/`Desktop`/`Downloads` 目录。
- 只读打开使用 immutable SQLite DSN 与只读 WAL 叠加 VFS，读取已提交帧且不写 provider 目录。

### 7.4 四家统一执行器与租约

- `internal/adapter` 注册 `codex`、`agy`、`dsh`、`mcode` 四个 Runner，全部：
  独立进程组（`Setpgid`、TERM→KILL、5 秒宽限）、严格子进程环境（固定 `NO_PROXY`、
  仅按需作用域代理）、stdout JSON 事件流解析、失败隔离；`readonly` 不取写租约，
  `workspace`/`elevated_once` 取按 `workspace_key` 的写租约并续租。
- 能力差异：Codex / Antigravity / DSF 支持 resume、stream JSON 与附加目录；MiniMax 支持
  resume/stream JSON，不支持 `--add-dir`，图片通过 `--file` 传入、提示词走 stdin。
  Antigravity 仅把 CLI 会话 ID 传给 `--conversation`，桌面会话以有界只读上下文摘要接入，
  不冒充可续接 CLI 会话。
- 模型与推理：`GET /v0/engines/catalog` 读取 `agy models`、Codex 模型缓存、MiniMax 配置；
  DSF 沿用 headless 默认配置（`supports_model=false`、`supports_effort=false`）；
  Codex 汇总已发现模型的有效推理等级（`minimal`/`low`/`medium`/`high`/`xhigh`/`max`
  顺序去重）填入引擎级 `default_efforts`，缓存缺失或无任何等级时兜底
  `low,medium,high,xhigh`，使未选具体模型时仍可配置 `--effort`；模型/推理/图片能力均以
  目录返回为准。
- 跨角色派发：`handoff`（带 prompt）或回复/代码块转派只创建 `handoff` gate；`decide`
  批准时校验 subject/rev/epoch 并在同事务消费 gate，只触发一次 `DispatchJob`；重复批准
  幂等返回。根预算、深度、折返检测在创建提案前执行。

### 7.5 APNs 锁屏推送（Wave 3b，延续到当前）

- 启动参数（全可选）：`--apns-key-file`、`--apns-key-id`、`--apns-team-id`、`--apns-topic`、
  `--apns-env`（默认 `sandbox`）、`--apns-proxy`、`--apns-preview`（默认 `none`，可选
  `none|summary`；未显式传参时只读 `<data-dir>/apns-preview.mode`，去除首尾空白并转小写后
  仅 `summary` 启用，其余或文件不存在回退 `none`；显式传参优先且非法值启动即报错）。开启时
  启动日志打印 `apns push enabled (env=<env> preview=<none|summary>)`。`--apns-key-file` 为空时静默关闭；
  非空时前四个必填；`.p8` 永远不入仓库。实现为 Go 标准库 ES256 provider JWT
  （45 分钟缓存、HTTP/2、64 容量异步队列、10 秒单请求超时、无效 token 自动清空）。
- 只有 4 类事件触发：`gate.created`、`report.ready`、`report.done`、`control.stopped`。
  载荷只包含身份字段（`kind`、`mission_id`、可选 `gate_id`）与 `aps.alert` 三段文案
  （`title`/`subtitle`/可选 `body`）；标题按角色展示名与结构化状态生成，副标题为工作区键与
  议题标题（不同时拼接），正文为中性结构化短说明。`PushEventMetadata` 在单读事务内只提取
  议题标题、工作区键、角色/转派目标角色展示名、门禁类型、报告成败态（`done`/`failed`/
  `external_sync`，Wave 7e 起优先由结构化字段判定）与 `artifact_ids` 数量；`internal/apns` 将 `MissionTitle`（≤36 runes）、
  `WorkspaceKey`（≤24）、`RoleName`（≤16）、`TargetRoleName`（≤16）统一去换行/控制字符并按
  rune 截断；`CollapseID` 仍只由 `kind`/`mission_id`/`gate_id` 派生。**不含**问题/选项/原因/
  回复/正文/路径/错误详情/余额/Token。
- **可选脱敏首句摘要（Wave 6d）**：`protocol.PushMetadata` 新增可选 `Preview` 字段；
  `Hub.PushEventMetadataWithPreview(ctx, ev, includePreview)` 仅在 `includePreview=true` 时
  按需提取候选原文（`report.done` 取 `body_json.outcome` 覆盖正常/外部同步/失败；
  `gate.created` 的 `risk` 优先 `reason` 回退 `question`，`handoff` 优先 `prompt` 回退
  `objective_ref`，`question`/`plan`/`scope_change` 取 `question`；`report.ready` 不暴露
  `staged_path` 而留空），先按 UTF-8 rune 截断到 ≤ 512 runes；原
  `PushEventMetadata(ctx, ev)` 签名不变并以 `includePreview=false` 保持零正文基线。
  `dispatchAPNSPushEvent` 仅在 `previewMode == "summary"` 传 `includePreview=true` 并填充
  `apns.Notification.Preview`。`internal/apns.sanitizePushPreview` 统一强制脱敏：去掉开头
  `【外部会话同步】` 标记、剔除围栏代码块、Markdown 链接折叠为展示文字、剥离行首 Markdown
  前缀与 `**`/`__`/反引号、移除 URL、绝对/家目录路径、`Bearer`/`sk-`/`ghp_`/JWT 等凭据与
  长不透明 Token 以及金额/余额字样，提取第一段可读内容合并为单行并截断到 ≤ 80 runes
  （超长末尾补 `…`）；`Preview` 为空或清洗后为空时回退原有中性结构化 Body，`none` 模式
  保持原样。`CollapseID` 与 `aps.alert` 键白名单（`title`/`subtitle`/`body`）不变。
- **结构化 `report.done` 分类（Wave 7e）**：`report.done` 的 `OutcomeStatus` 先读结构化
  字段——`origin="external_sync"` 直接归 `external_sync`；`origin` 为空时保留旧外部同步
  标记启发式（`external_sync` 布尔/字符串、`status` 或 `kind` 为 `external_sync`、`outcome`
  含 `【外部会话同步】` 或 `external_sync`）；随后 `outcome_status` 为 `failed`/`interrupted`
  归 `failed`、为 `done` 归 `done`；`outcome_status` 缺失或不可识别时才回退旧失败启发式
  （`failed` 布尔、`status` 为 `failed`/`error`、`outcome` 以 `执行失败` 开头），其余归
  `done`。因此
  启动恢复补写的 `outcome_status="interrupted"` 报告映射到 `failed` 推送类别，
  `origin="external_sync"` 映射到 `external_sync` 类别；`PushMetadata` 字段集与
  `aps.alert` 键白名单不变，推送仍只携带分类结果，不复制 `outcome` 正文。
- 客户端 entitlement 只有两份平台文件：iOS `aps-environment = development`、macOS
  `com.apple.developer.aps-environment = development`；当前是开发环境，未做生产分发切换。
  `POST /v0/devices/apns` 只能改当前设备自己的 token。设备表只存 `apns_token` 值（服务端
  需要投递），不向客户端快照返回；设备 token 与 Bearer 是两套不同凭据。

## 8. 四家 Harness 的最新实测事实（2026-12-30 口径）

| 家族（默认角色） | 显式压缩事件 / 遥测落点 | 当前额度接入 | 当前执行接入 |
|---|---|---|---|
| **Antigravity (`agy`)**（大脑） | `type = CHECKPOINT`；`source = SYSTEM`，`status = DONE`，content 以 `# Resuming from a compaction` 开头；自带 input/output/cache_read token；`brain/<uuid>/.system_generated/logs/**.jsonl` | `agy usage --json`，可选 `--agy-proxy`；解析分组/bucket 与 TSV | `agy` Runner：`--output-format stream-json`、`--no-server`、`--print=...`，支持 resume/附加目录/模型/推理；桌面会话仅上下文摘要 |
| **Codex**（评审） | 顶层 `compacted` 记录 + window 链；另有 `response_item/compaction`；`~/.codex/sessions/**/rollout-*.jsonl` 逐轮 token 与 `model_context_window` | 本地 rollout `event_msg/token_count.rate_limits`（`--codex-sessions-dir`） | `codex` Runner：`exec --json`，支持 resume、`-C`、`--add-dir`、模型/推理；resume 时按 CLI 能力省略不支持的 flags |
| **DeepSeek Harness (`dsf` / `dsh`)**（执行官） | `compaction/start` → `prune` → `summary` → `end`；`~/.dsh/sessions/.../session.v4.jsonl.zstd` 经流式解压读取 | 官方账户余额：本地 `refs.DEEPSEEK_API_KEY` → `/user/balance`；缺失时 `unconfigured` | `dsh --profile headless --json`；权限映射到 `--permission-mode` + `--approval-policy never`；支持 `--session-id`、`--add-dir`、临时凭据 patch 与 stdin/summary 解析 |
| **MiniMax Code (`mcode` / `m4`)**（测绘） | `role = compactionSummary`、`tokensBefore`、`message.usage`；`~/.minimax/v2/sessions/.../messages.jsonl` + `runtime-state.sqlite` | 官方 coding plan 5 小时 + 每周双窗口：`~/.minimax/auth/prod/{cn,global}/mcode-public/auth.json` | `mcode exec --output-format stream-json --cwd ...`，`--permission smart|full`，支持 `--session`、`--model`、`--effort`、`--file`，提示词 stdin；不支持 `--add-dir` |

## 9. 客户端工作区文件预览（Wave 5e 细节）

- **链接解析**：`WorkspaceFileLinkParser.parse(_ url: URL)` 只识别 `scheme == "file"`；
  `http`/`https`/`mailto`/相对网页链接原样返回 `nil`，由系统处理。`URL.path` 负责百分号
  解码（中文路径可用）；fragment 支持 `#L10`、`#L10-L25`、`#L10-25`（大小写 `L` 均可），
  单行锚点规范化为起止相同，倒序范围收敛到起始行。
- **拦截位置**：`MarkdownMessageView` 接受可选 `onOpenFileLink`（默认 `nil` 保持兼容），
  通过 `.environment(\.openURL, OpenURLAction)` 拦截命中链接并返回 `.handled`，未命中或
  回调为空时返回 `.systemAction`。嵌套 Markdown 富文本视图传递同一回调。
- **入口**：议题消息气泡与「多轮会话记录」页的 `MarkdownMessageView` 都接入；打开预览前
  iOS 先收起键盘。预览内部点击其他 `file://` 链接压栈继续跳转，可返回上一个文件。
- **渲染**：
  - `markdown`：顶部「渲染 / 原文」分段切换；默认 `MarkdownMessageView` 完整富文本（表格、
    引用、嵌套列表、代码块、复制/转派给…），代码块转派会关闭预览并填入议题输入栏；
  - `code`：行号列 + 纯 Swift 轻量语法着色（关键字、行/块注释、字符串、数字，系统语义色
    自适应深浅色，零第三方依赖）；横向与纵向滚动防长行折行；带 `highlight_start` 时用
    `ScrollViewReader` 自动滚动定位，并用柔和强调底色高亮整个区间；
  - `text`：等宽文本 + 行号 + 一键复制。
- **状态**：截断显示「文件较长，当前显示前 128 KB」；读取中显示进度；错误直接展示服务端
  返回的中文说明（敏感文件/越界/二进制/未绑定工作区），并保留重试与完成按钮。

## 10. Mac 本机配对管理（Wave 5f / 6c 细节）

- **范围与边界**：签发配对码、查看设备、撤销设备与删除/清空已撤销记录只允许在这台 Mac 本机通过
  `pigeond admin` + 私有 UDS（`~/.pigeon/pigeond.sock`，0600）执行；远程 HTTP `/v0/*`
  路由数保持 20 条，删除与清空只走本机私有 CLI，iOS/iPadOS 客户端不包含该能力。
  不改 `go.mod` / `go.sum`、SQLite schema 与 `internal/mcp`。
- **`Storage/LocalPairingAdmin.swift`**：
  - 跨平台纯值模型 `LocalPairingCode`（`code`、`expiresAt`、`expiresAtDate`、`ttlSeconds`）、
    `LocalPairedDevice`（`id`、`name`、`platform`、`active`、`lastSeenAt`、`revokedAt`）与
    `LocalPairingAdminParser`；解析 `pair` / `devices` / `revoke-device` / `delete-device` /
    `prune-revoked-devices` 的 `AdminResponse` 成功与 `ok: false` 错误信封（错误消息取
    `error.message`），其中 `parseDeleteDevice(from:)` 确认已删除并返回设备 ID，
    `parsePruneRevokedDevices(from:)` 返回删除数量；校验 TTL 为 `1..180`，并从
    `tailscale serve status` 输出提取首个 `https://` URL。
  - 仅 `#if os(macOS)` 的 `LocalPairingAdminClient`：用 `Foundation.Process` 异步非阻塞调用
    本机 `pigeond admin`；二进制查找顺序为 `PIGEON_ADMIN_BIN` → `~/.pigeon/bin/pigeond` →
    `/usr/local/bin/pigeond` → `/opt/homebrew/bin/pigeond`，socket 为 `PIGEON_SOCKET` →
    `~/.pigeon/pigeond.sock`；`isAvailable` 检查二进制与 socket 是否存在；提供
    `createPairing(name:platform:ttlSeconds:)`、`listDevices()`、`revokeDevice(id:)`、
    `deleteDevice(id:)`、`pruneRevokedDevices()` 与 `detectTailscaleServeURL()`。明文配对码
    只在返回值/UI 内存与用户主动复制的剪贴板中出现，不写 UserDefaults、磁盘文件、日志或
    管理报告。
- **Mac UI（`PairingConnectionView.swift`）**：所有平台共用「设置」页；已配对时按逻辑分组
  展示工作台配置（仅 iPhone 3 Tab）、外观、本机连接、锁屏推送提醒、诊断与高级说明；仅在
  macOS 且 `LocalPairingAdminClient.isAvailable` 时显示「设备配对管理（本机）」分组与两块卡片：
  - 「添加其他设备（本机签发配对码）」：设备名（可选）、平台分段（`iOS / iPadOS`、`macOS`）、
    有效期分段（`60 秒` / `180 秒`，默认 `180 秒`）与「生成一次性配对码」；结果区展示服务端
    地址（优先 `store.serverURL`，否则 `tailscale serve` 检测结果，可复制）、等宽配对码、
    一键复制、每秒刷新的剩余倒计时与「清除」；倒计时归零或 `onDisappear` 自动清空内存中的
    明文配对码，归零时提示已过期。
  - 「已配对设备」：进入页面自动加载并支持「刷新」；主列表只展示活跃设备（优先本机，其次按
    `lastSeenAt` 降序，无活跃设备时显示「暂无活跃设备」），每行显示设备名、平台徽标、是否本机
    （对比 `store.pairedDevice?.id`）、状态与最后在线时间；活跃设备提供带二次确认的「撤销」，
    撤销本机时额外提示将立即断开当前连接。若存在已撤销记录，主列表下方展示默认折叠的
    「已撤销记录（N）」（按 `revokedAt` 降序）：展开后顶部「清空全部」经 `.alert` 二次确认
    调用 `pruneRevokedDevices()` 并刷新，每条已撤销设备右侧提供紧凑「删除」按钮，删除中禁用并
    调用 `deleteDevice(id:)`，成功后移除并刷新；两者仅作用于已撤销记录。
- **终端脚本（`scripts/pigeon-pair.sh`，chmod 755）**：`#!/usr/bin/env bash` +
  `set -euo pipefail`；二进制顺序 `$PIGEON_ADMIN_BIN` → `$HOME/.pigeon/bin/pigeond` →
  `command -v pigeond`，socket 默认 `${PIGEON_SOCKET:-$HOME/.pigeon/pigeond.sock}`，平台默认
  `ios`，有效期默认 `180` 并校验 `1..180` 整数。支持
  `pigeon-pair [设备名] [ios|macos] [ttl]` 与 `--name`、`--platform`、`--ttl`、`--socket`、
  `--bin`、`--no-copy`、`--list`、`--revoke <device-id>`、`--delete <device-id>`、
  `--prune-revoked`、`-h|--help`。调用
  `pigeond admin` 后通过 stdin 交给 `python3` 解析 JSON（不把配对码放进子进程命令行参数），
  尝试从 `tailscale serve status` 提取 `https://*.ts.net` 地址；macOS 上默认用 `pbcopy`
  只复制配对码本体（`--no-copy` 关闭）并打印剩余有效期与过期时间；`--list` 输出设备 ID、名称、
  平台、活跃/已撤销状态、最后在线时间表格；`--revoke` 撤销设备并打印结果；`--delete` 调用
  `pigeond admin delete-device` 删除单条已撤销记录并输出设备 ID；`--prune-revoked` 调用
  `pigeond admin prune-revoked-devices` 清空全部已撤销记录并输出删除条数。
- **测试（`LocalPairingAdminTests.swift`）**：覆盖 `pair` / `devices` / `revoke-device` /
  `delete-device` / `prune-revoked-devices` 成功与错误 JSON 解码、`tailscale serve status`
  URL 提取、TTL 边界校验，以及 macOS 下用临时可执行脚本验证 `LocalPairingAdminClient` 的
  端到端进程调用（含 `deleteDevice(id:)` / `pruneRevokedDevices()`）与错误传递；同时覆盖
  外观枚举与偏好持久化。

## 11. 全端外观与暗黑模式（Wave 5f 细节）

- **偏好模型**：`ConnectionProfileStore.swift` 新增公开枚举
  `PigeonAppearancePreference: String, CaseIterable, Identifiable, Sendable`，包含
  `system`（跟随系统）、`light`（浅色）、`dark`（暗黑），`id` 为 `rawValue`；提供中文
  `displayName`（以及 `label` 别名）和 `colorScheme`（分别为 `nil` / `.light` / `.dark`）。
- **持久化**：`ConnectionProfileStore` 增加 `loadAppearance()` / `saveAppearance(_:)`，
  并提供默认实现保持旧的自定义实现兼容；`InMemoryProfileStore` 保存内存值，
  `UserDefaultsProfileStore` 以 `pigeon.appearance.preference` 保存原始值，缺失或无法识别
  时回退为 `system`。外观偏好不是凭据，解除本地连接、401 撤销或重新配对都不会清空。
- **Store 与应用**：`PigeonStore` 在初始化时读取持久化偏好，暴露
  `appearancePreference`（及 `appearance` 别名）与 `setAppearance(_:)`（及
  `setAppearancePreference(_:)`），变更立即写入 profile store；`PigeonRootView` 在根视图应用
  `.preferredColorScheme(store.appearancePreference.colorScheme)`，覆盖配对页与主界面。
- **UI**：共享的 `PairingConnectionView` 在「设置」页的「外观」分组提供外观分段选择器
  （跟随系统 / 浅色 / 暗黑），Mac / iPad / iPhone 使用同一入口；选择后立即生效并持久化。
- **测试（`LocalPairingAdminTests.swift`）**：覆盖枚举用例/文案/`colorScheme`、内存与
  UserDefaults 持久化往返，以及 `PigeonStore` 初始化加载与设置写回。

## 12. 当前边界与未做事项（不要提前当成功能）

1. **文件预览只读**：不提供远程写入、下载原文件、目录浏览或任意宿主机路径读取；只开放
   议题已绑定工作区根内的常规文本文件，敏感名/符号链接逃逸/二进制/超限均按上述规则拒绝或截断。
2. **工作区预览不缓存正文**：客户端只在预览 sheet 内存中显示服务端返回内容，不写盘、不日志；
   重新打开会重新请求。
3. **会话历史只读**：`SessionHistory` 只读取已绑定会话的最近窗口，不提供在 Pigeon 中编辑
   provider 原始会话或跨 provider 迁移；每轮 16 KiB 截断。
4. **APNs 仍为开发 entitlement**：生产分发切换、APNs Key 轮换和真机生产环境验证尚未纳入；
   推送继续只发脱敏摘要。
5. **无取消归档**：`archive_mission` 不可逆（可删除但不可恢复为 active）；删除不可撤销。
6. **租约没有独立设备命令**：写租约由执行器在 `workspace`/`elevated_once` 派发时自动获取与
   续租/释放，不开放给客户端手动抢占。
7. **上行 MCP 工具集固定为 4 个**：`report`/`ask_human`/`gate_wait`/`handoff`；没有任意
   文件读写工具。
8. **移动端后台限制**：iOS 后台不能常驻同步；APNs 是唯一离机提醒通道，回到前台按事件
   游标补读。
9. **本机配对管理仅 macOS 本机**：Mac 客户端卡片只在 macOS 且本机存在 `pigeond` 与私有
   socket 时出现；iOS/iPadOS 不包含签发或撤销入口，远程 HTTP 不开放相关路由；签发与撤销仍
   要求本机私有 UDS 权限。
10. **外观偏好仅本机保存**：跟随系统 / 浅色 / 暗黑保存在该设备 UserDefaults 中，不通过
    服务端同步到其它设备，也不随配对凭据清除。
11. **议题内角色最近选择仅本机保存**：模型、推理层级、授权档位与会话模式按
    `(missionID, slot)` 存在该设备 UserDefaults 中，不跨设备同步；角色系统默认值才通过
    SQLite schema v6 与同步快照/事件全端同步。删除议题时会清理该议题对应的本地选择。

## 13. 三端导航重构（Wave 5g 细节）

- **根布局（`PigeonRootView.swift`）**：`SidebarShellView` 为跨平台双栏侧边栏；macOS 始终
  使用；iOS 读取 `horizontalSizeClass`，`.regular`（iPad 常规宽度）使用 `SidebarShellView`，
  其余紧凑宽度（iPhone 与极窄 Slide Over）使用 `PhoneShellView`。未配对或 401 失效落地页
  仍为独立的「连接与配对」页。
- **侧边栏（`SidebarShellView`）**：`NavigationSplitView` + `.navigationSplitViewStyle(.balanced)`。
  上半部分按 `workspace_key` 分组展示活跃议题，含「已归档（N）」折叠组，工具栏 `+` 为
  「新建议题」；下方 `Section("全局")` 固定 4 项且顺序为：全局额度（`gauge.with.needle`）、
  工作区（`folder.badge.gearshape`）、角色管理（`person.2.badge.gearshape`）、设置
  （`gearshape`）。详情页嵌入 `MissionChatView(isEmbeddedInSidebar: true)`。
- **删除平滑切换**：`MissionChatView` 在 `isEmbeddedInSidebar == true` 时 `dismissIfDeleted()`
  不调用 `dismiss()`，由 `SidebarShellView.ensureSelection` 切换到下一条活跃议题（或清空
  选择）。`SidebarShellView` 保留 `applyPendingMissionNavigation()`，Mac 与 iPad 点击推送
  通知均可直接切到目标议题并触发前台补读。
- **iPhone 三 Tab（`PhoneShellView`）**：Tab 0「议题」（`text.bubble`，`NavigationStack` +
  `MissionListView` + `MissionChatView`）；Tab 1「额度」（`gauge.with.needle`，`QuotaView`）；
  Tab 2「设置」（`gearshape`，`PairingConnectionView(showWorkspaceAndRoleNavigation: true)`）。
  通知点击仍跳回 Tab 0 并压入目标议题路径。
- **设置页（`PairingConnectionView`）**：新增 `showWorkspaceAndRoleNavigation` 参数（仅 iPhone
  3 Tab 传 `true`）。已配对时标题与顶部标题为「设置」，副标题说明管理工作台配置、外观、
  推送与连接；iPhone 顶部展示「工作台配置」卡片（工作区管理 → `WorkspaceBindingView`、
  角色管理 → `RoleManagementView`）；之后依次为外观、本机连接（已配对设备状态 + 解除本地
  连接）、锁屏推送提醒、仅 macOS 本机可见的「设备配对管理（本机）」（添加其他设备 +
  已配对设备列表与撤销）以及折叠的「诊断与高级说明」。未配对/401 失效时标题仍为
  「连接与配对」，仅聚焦配对表单与外观切换，不显示工作台配置入口。
- **统一命名**：用户可见文案统一使用「议题」（含新建、重命名、归档、删除、备忘、空态、
  错误提示、菜单与无障碍标签）；协议字段（`mission_id`、`create_mission` 等）与 Swift
  类型名（`MissionChatView` 等）保持不变。

## 14. 角色默认执行配置与议题内记忆（Wave 5j 细节）

- **存储（schema v5/v6）**：`role_profiles` 追加 `default_model`、`default_reasoning_effort`、
  `default_permission` 与 `default_session_mode`；`default_permission` 的 CHECK 允许空字符串、
  `readonly`、`workspace` 与 `elevated_once`，`default_session_mode` 的 CHECK 允许空字符串、
  `resume` 与 `new`。迁移只做缺失列补齐，兼容已有旧版数据与迁移测试夹具。
- **协议与领域**：`protocol.RoleProfile` 与 `DeviceCommand` 新增同名 snake_case 可选字段
  （`omitempty`）；`UpsertRole` 校验模型/推理为安全引用（分别 ≤256/≤64 字节）、授权档位与
  会话模式白名单（`''`/`resume`/`new`，非法值返回 `INVALID_ARGUMENT`），写入表并在回执、
  `role.upserted` 投影与 `Snapshot.Roles` 完整返回；`EnsureDefaultRoles` 种子同样保留这些
  默认值。
- **客户端角色管理**：`RoleManagementView` 统一显示 Antigravity / Codex / DSF / MiniMax，
  移除过时的额度提示文案；`RoleManagementView` 与 `RoleEditorSheet` 主动拉取引擎目录；
  编辑表单提供默认模型、默认推理层级、默认授权档位与默认会话续接四项配置（目录缺失时模型
  可用文本输入），不支持推理档位的引擎或无推理档位的模型显示明确只读说明（如「当前引擎沿用
  默认推理配置」/「所选模型不提供单独推理程度」），角色卡片展示当前默认摘要（含会话新开/
  续接）。
- **议题内记忆与回退**：`MissionRoleExecutionPreference` 以 `(missionID, slot)` 为键保存在
  `ConnectionProfileStore`（生产为 UserDefaults，非机密），覆盖模型、推理层级、授权档位与
  `sessionMode`（旧本地缓存缺字段时解码为空字符串）；`PigeonStore` 提供读写与
  `resolvedRoleExecution`。解析顺序统一为：当前议题该角色覆写 → 角色全局默认 → 系统默认
  （模型/推理为空沿用引擎默认，授权档位回退工作区默认权限，会话模式回退 `.resume`）。
  议题输入栏移除页面级共享会话偏好，改为按选中的 `@角色` 实时解析，切换角色自动切换其
  本议题会话模式与推理程度；`applyPreparedNewSession` 写入 `.new`、`applyBoundSession` 写入
  `.resume`、转派不覆盖目标角色偏好；解析为 `.new` 时即使已绑定会话，发送也传
  `nativeSessionID = nil`。模型与推理目录校验只影响胶囊里的可选菜单；已存的最近选择与角色
  默认值仍会随派发下发。
- **验收**：Go 覆盖 v4→v5 无损迁移、角色默认读写/校验/事件投影/Snapshot；Swift 覆盖旧
  角色载荷解码默认空值、新字段往返、`upsert_role` 命令下发、议题级隔离/重载、角色默认回退、
  UserDefaults 持久化与命令字段编码。

## 15. 优雅热更与启动恢复对账（Wave 5k 细节）

- **排空重启**：`adapter.Manager.RequestDrain` 在 `m.mu` 下置 `draining`；无在途执行时立即
  异步触发回调，有在途执行时等待最后一个任务完成 `fireDispatchFinished` 并从 `runs` 移除后
  只触发一次回调。重复请求返回 `(active_runs, true)`，不会重复调度回调。排空期间
  `HandleDispatch` 不再启动子进程，直接上报 `RELOADING` 失败报告。
- **仅本机私有入口**：`uds.Server` 注册 `AdminReload = "reload"`；未配置 handler 时返回
  `UNAVAILABLE`，配置后调用 handler 并由 `adminOK` 返回
  `{"scheduled":true,"already_scheduled":...,"active_runs":...}`。该路由只存在于 `0600`
  UDS 的 `/v0/admin/reload`，远程 HTTP `/v0/*` 不暴露 reload/restart。
- **干净退出**：`cmd/pigeond serve` 同时等待信号取消或 reload 取消，走同一条
  `apiSrv.Shutdown → srv.Shutdown → stopObserver → apnsClient.Close → st.Close →
  removeMarker` 流程；reload 不调用 `Hub.Stop`，因此 `control_state.stopped` 保持 `0`，
  LaunchAgent `KeepAlive=true` 自动拉起新进程。CLI
  `pigeond admin reload --socket <path>` 通过 `uds/client.Admin(ctx, "reload", struct{}{})`
  请求并打印 JSON。
- **启动对账**：`Hub.Recover` 在原有 gate/lease 过期扫描后，于一个写事务中扫描
  `active=1 AND state='running'` 的会话，将 `state` 复位为 `idle`、清空 `active_turn_id`、
  递增 `rev` 并追加 `session.updated` 事件。随后按活跃未归档议题的消息时间顺序，以角色
  （`slot`，优先取会话归属角色，缺失时回退 `author_id`）归并 `report.progress`；
  后续出现同角色 `report.done` 或带目标 `slot` 的 `command.dispatch` 则清除待收尾项，
  否则补插一条 `report.done`：
  `outcome = "服务已重启，上一条在途执行已中断；请核对进度或按需重新派发。"`，
  `artifact_ids = []`，并追加 `message.appended` 事件。Wave 7e 起该补写报告同时携带
  `outcome_status="interrupted"`、`origin="recovery"`（不写 `truncated`），保留上述旧文本
  不变，推送按结构化字段归入 `failed` 类别；历史缺少结构化字段的恢复行仍按旧启发式分类。
  `RecoveryResult` 新增
  `reconciled_sessions` 与 `closed_progress_reports` 计数；重复启动恢复保持幂等，正常
  `report.progress → report.done` 历史不会重复补写，归档议题不参与。
- **测试**：`adapter` 覆盖零/单在途任务的排空时机、重复调用幂等与排空期间新派发
  `RELOADING`；`uds` 覆盖 `/v0/admin/reload` 未注册与成功/失败回调；`core` 覆盖遗留
  `running` 会话复位、断尾进度补写、归档跳过、正常历史不重复与二次恢复幂等。

## 16. 结构化推送与即选即生效弹窗（Wave 6b 细节）

- **APNs 方案 A（零正文上云）**：`protocol.PushMetadata` 只含 `MissionTitle`、`WorkspaceKey`、
  `RoleName`、`TargetRoleName`、`GateKind`、`OutcomeStatus`、`ArtifactCount` 等中性结构化字段；
  `Hub.PushEventMetadata` 在单读事务内按 `mission_id`/`entity_ref`/`kind` 读取 `missions`、
  `gates`、`sessions`、`role_profiles` 与 `messages`，`gate.created` 只解析 `target_slot` 映射
  转派目标角色，`report.done` 仅从 `body_json` 分类外部同步/失败/完成并统计 `artifact_ids`，
  绝不复制正文、问题、选项、原因、路径、错误详情、余额或 Token。`apns.Notification` 保持严格
  白名单字段（`Kind`、`MissionID`、`MissionTitle`、`WorkspaceKey`、`GateID`、`GateKind`、
  `RoleName`、`TargetRoleName`、`OutcomeStatus`、`ArtifactCount`），Wave 6d 追加的
  `Preview` 仅在 `summary` 模式下由 `sanitizePushPreview` 强制脱敏后生成 Body；`BuildPayload`
  生成 `title`/`subtitle`/`body` 三段文案并做字段级 rune 截断与换行/控制字符清洗。
- **`report.done` 结构化优先（Wave 7e）**：`report.done` 的 `OutcomeStatus` 不再只看旧文本
  前缀，而是按 §17.2 的优先级表先判 `origin`（`external_sync`）、再判
  `outcome_status`（`failed`/`interrupted` → `failed`，`done` → `done`）；`origin` 仅在
  缺失/空白时回退旧外部同步标记，`outcome_status` 仅在缺失或不可识别时回退 `执行失败`
  前缀启发式；`interrupted` 与 `failed` 同归
  `failed`，`external_sync` origin 归 `external_sync`。`PushMetadata.OutcomeStatus` 仍只有
  `done`/`failed`/`external_sync` 三值，不新增推送字段，也不改变 `aps.alert` 白名单。
- **统一关闭**：`Components.swift` 新增共享 `SheetCloseButton`（`xmark` 图标、iOS 44pt /
  macOS 32pt 热区、`.accessibilityLabel("关闭")`）与 `.pigeonSheetClose` 工具栏位置（iOS
  `.topBarTrailing`、macOS `.confirmationAction`）；`BindSessionSheet`、
  `WorkspaceBindingView`、`SessionHistorySheet`、`ArtifactPreviewSheet`、
  `WorkspaceFilePreviewSheet`、`MissionChatView` 会话健康度弹窗、`PigeonImagePreviewSheet` 与
  `NewMissionSheet` 的原文字关闭/取消按钮统一替换为右上角 `×`；未设置
  任何交互式关闭拦截，保留原生下拉与 iPad 点空白区关闭；删除议题/归档议题/删除角色/
  删除工作区/撤销设备等系统确认框及重命名 Alert 保留原生「取消」安全护栏。
- **角色编辑即选即生效**：`RoleEditorSheet` 对已有角色移除底部取消/保存按钮栏，仅在同步中、
  已自动保存或校验/保存错误时显示轻量提示；色标、绑定引擎、默认模型菜单选择、默认推理层级、
  默认授权档位、默认会话续接与启用开关变更立即自动保存；名称、职责说明与自由输入模型名
  500ms 防抖保存；`onDisappear` 对仍未落盘的合法改动触发一次最终自动保存。保存队列串行合并
  （在途时记录 pending，结束后取最新表单快照继续），且每次调用 `store.upsertRole` 都从
  `store.roles` 读取该 slot 的最新 `rev`。新建角色保留底部「创建角色」主按钮与右上角 `×`。
- **工作区编辑即选即生效**：`WorkspaceEditorSheet` 对已有工作区移除保存按钮，默认权限档位
  一选即保存，主目录/附加目录/项目提示在合法变更后 500ms 防抖保存并在关闭前补存，显示轻量
  「已保存」提示；新建工作区保留表单内「添加工作区」主按钮与右上角 `×`。
- **验收**：`internal/apns` 覆盖 `Notification` 字段反射白名单、`aps.alert` 键白名单
  （`title`/`subtitle`/`body`）、完成/失败/外部同步/风险/转派/计划/产物数量等场景与禁词检查；
  `internal/core` 覆盖角色与转派目标展示名、议题标题/工作区键、门禁类型、报告成败态（含按
  `op_id` 回退）与产物计数，且不泄露正文；全量 `go test -race -count=1 ./...` 与 `swift test`
  通过。

## 17. Wave 7 架构收口（7a–7e 细节）

### 17.1 7a–7d 实现要点

- **7a（P0 并发与双端止血）**：`BeginExecution` 重新校验持久化派发操作的 `epoch` 与当前
  `control_state.epoch`，Stop/Rearm 后迟到的异步派发不能重新入场；`HandleDispatch` 在同一
  临界区内完成同工作区写冲突判定与 `runs` 占位，避免两个写任务互相判定冲突而双拒；写租约
  续期走严格 `RenewWorkspaceLease(expectedFence)`，fence 过期即取消执行、等待协程退出后再
  释放。外部观察把水位决策抽为纯函数，写事务内再次复核 session 归属、`active_turn_id` 与
  挂载，完成回调只在终报成功落库后推进水位。遥测完整 UUID 只做精确匹配，短引用仅在候选
  唯一命中时返回。Swift 输入栏点击时冻结 `ComposerIntent`（角色、权限、模型、推理、会话与
  图片），以 `draftRevision`/图片修订号决定回执后清空内容，防异步传图期间切角色漂移与误清
  草稿；事件投影补 `mission_rev`，Reducer 单调合并。新增真实 `*core.Hub` 执行方法测试。
- **7b（守卫升级与引擎能力表）**：`archguard` 修正 `isStdlib` 对 `pigeon/internal/...` 的
  误判并加入反例自检；额度 HTTP 客户端从 `internal/protocol` 移入
  `internal/quota/http_client.go`，共享协议包保持纯净；补齐 protocol 纯净、observer 只读
  与 INV-1 引擎中立守卫。`internal/engine` 以单张静态
  `Spec` 表定义四家引擎的规范 id、别名、展示名、hint keys 与能力，
  `adapter`/`discovery`/`telemetry`/`observer`/`cmd/pigeond` 统一读取；Swift
  `EngineRegistry` 逐字段镜像，集中角色引擎选项与推理档位回退，移除重复的 `agy` 特判。
- **7c（同包拆分与收敛）**：`internal/core/gates.go` 拆入 `dispatch_cmd.go`、
  `handoff_proposal.go`、`elevated_retry.go`、`execution_lifecycle.go`、`workspace.go`、
  `hooks.go` 等文件（保持包内 `cmdMu` 与 `*Tx` 契约不变）；`discovery.go` 拆为分引擎文件加
  `scanner.go`/`projects.go`/`matcher.go`/`sqlite_helpers.go`；`adapter/manager.go` 拆出 `execute.go`、
  `run_sink.go`、`attachments.go`、`lease_renew.go`；`cmd/pigeond/main.go` 拆为 `serve.go`、
  `admin.go`、`mcp.go`、`shutdown.go`、`roles_wiring.go`、`role_refresh.go`、
  `apns_preview.go`；`store/queries.go` 按表拆分。抽取 `internal/rosqlite` 与
  `internal/pollcache`，并补齐 rosqlite 唯一入口、pollcache 叶包/导入面守卫；
  `roleRefreshCoalescer` 以单 worker 串行执行并合并后续触发、隔离
  panic、关闭时排空；reload 与信号退出统一由 `shutdownCoordinator` 调用同一 `RequestDrain`。
  Wave 7 未拆分、仍保持单文件的 Go 热点为 `internal/observer/providers.go`（1,047 行，
  当前最大 Go 生产文件）、`internal/observer/history.go`（798 行）与
  `internal/api/server.go`（966 行）；Swift `Models/PigeonModels.swift`（1,802 行）也未拆分。
- **7d（Apple 端解耦）**：`PigeonStore` 保留门面并清理 7 个零消费 `@Published`；
  `ConnectionCoordinator` 让无变化心跳产生空更新（不写 `@Published`），
  `MissionRefreshCoordinator` 以全局单调序号 + sync generation + stream id 仲裁快照/消息
  刷新，旧响应、跨代响应与流重置不覆盖新投影，失败/取消不清 pending。`MissionChatView`
  拆出 `MissionHeaderView`、`MissionTimelineView`、`MessageRowView`、
  `MissionComposerView`、`MissionTelemetryPopover`；消息行只消费不可变
  `MessageRowDisplayModel`，不再逐行观察 Store；议题遥测刷新键只随本议题活动会话投影变化，
  不再拼接全局 `highWater`。`MarkdownDocument` 从 `UI/` 移到 `State/`，引用块递归受
  `maxMarkdownNestingDepth = 2` 限制，块/行内解析使用有界缓存。Wave 6e 的非懒加载窗口
  `VStack`、底部哨兵与 `MissionChatScrollTests` 保留并适配新时间线；首屏窗口在后续性能
  批次由 25 条调整为 12 条（每次展开仍为 25 条）。

### 17.2 Wave 7e `report.done` 结构化契约

- **字段**：`protocol.ReportDone` 保留 `kind`/`outcome`/`artifact_ids`，新增可选
  `outcome_status`（`done`/`failed`/`interrupted`）、`origin`（`local_dispatch`/
  `external_sync`/`mcp_report`/`recovery`/`admin_report`）与 `truncated`；Go 三字段与
  `protocol.RunDoneReport.Truncated` 均 `omitempty`，历史行与旧生产者解码不变。Swift
  `ReportDoneBody` 三字段可选（缺失解码为 `nil`），`isFailure`/`isExternalSync`/
  `isTruncated` 与 `MessagePresentation.isFailedReportDone`/`isExternalSyncReportDone`/
  `isTruncatedReportDone` 提供判定：`origin` 非空时直接决定外部同步（仅缺失/空白才回退
  `【外部会话同步】` 前缀），`outcome_status` 识别到时决定失败态（缺失/未知才回退
  `执行失败` 前缀）；`renderedBody` 的外部同步徽标与去前缀以结构化 `origin` 为准。
- **生产者映射**：

| 生产者 | `outcome_status` | `origin` | `truncated` | 推送类别 |
|---|---|---|---|---|
| `ReportExecutionDone`（本机派发成功） | `done` | `local_dispatch` | 经 `run_sink` 传入的原始摘要 > 128 KiB、或核心直接截断 > 128 KiB 摘要、或传入 `Truncated=true` 时为 `true`，否则省略 | `done` |
| `ReportExecutionFailed`（本机派发失败） | `failed` | `local_dispatch` | 省略 | `failed` |
| `PublishObservedTurnReport`（外部会话同步） | `done` | `external_sync` | 原始回复 > 128 KiB（`artifactEligible`，无论是否成功生成产物卡）时为 `true`，否则省略 | `external_sync` |
| `Hub.Recover` 启动恢复补写 | `interrupted` | `recovery` | 省略 | `failed` |
| MCP `report(kind=done)` | `done` | `mcp_report` | 省略 | `done` |
| `pigeond admin report --status done` | `done` | `admin_report` | 省略 | `done` |
| `pigeond admin report --status failed` | `failed` | `admin_report` | 省略 | `failed` |

  文本兼容：失败报告仍以 `执行失败` 开头；外部同步仍保留 `【外部会话同步】\n` 前缀与只读
  产物说明；启动恢复仍使用原文「服务已重启，上一条在途执行已中断；请核对进度或按需重新
  派发。」，不迁移历史行。

- **推送类别优先级**（Go `classifyPushOutcome`）：

| 顺序 | 条件 | `PushMetadata.OutcomeStatus` |
|---:|---|---|
| 1 | `origin == "external_sync"` | `external_sync` |
| 2 | `origin` 为空且命中旧外部同步标记（`external_sync` 布尔/字符串、`status`/`kind` 为 `external_sync`、`outcome` 含 `【外部会话同步】` 或 `external_sync`） | `external_sync` |
| 3 | `outcome_status` 为 `failed` 或 `interrupted` | `failed` |
| 4 | `outcome_status == "done"` | `done` |
| 5 | 无结构化状态时回退旧失败启发式（`failed` 布尔、`status` 为 `failed`/`error`、`outcome` 以 `执行失败` 开头） | `failed` |
| 6 | 其余 | `done` |

- **共享脱敏契约夹具**：`testdata/contracts/report_done_fixtures.json`（schema
  `pigeon.report_done.contract_fixtures.v1`）实际由 Go 侧 5 个测试（
  `internal/protocol/contract_fixtures_test.go` 3 个、
  `internal/core/report_done_contract_test.go` 2 个）与 Swift 侧
  `ContractFixturesTests.swift` 的 4 个测试读取；该 Swift 文件另有 6 个使用内联 body 的
  测试，不读取共享夹具。`new_format` 6 个用例：
  `local_dispatch_done`、`local_dispatch_failed`、
  `external_sync_done_truncated`、`recovery_interrupted`、`mcp_report_done`、
  `admin_report_done`；`legacy_format` 3 个用例：`legacy_done`、`legacy_failed`、
  `legacy_external_sync`。每个用例含 `body` 与
  `expect{is_failure,is_external_sync,is_truncated,push_outcome_status}`。夹具只含合成文本
  与安全引用（如 `art_contract_external_01`），不含真实路径、域名/URL、凭据、邮箱、用户名
  或货币金额；`truncated` 仅在 `external_sync_done_truncated` 中为 `true`，其余新用例与全部
  历史用例均省略该键；历史用例的 `body` 只有 `kind`/`outcome`/`artifact_ids`。
- **边界常量**：

| 夹具常量 | 值 | 源码口径 |
|---|---:|---|
| `max_images` | 4 | `internal/core/artifact.go`：单条消息最多 4 张图片（`len(ids) > 4` 拒绝）；Swift 输入栏同样上限 4 |
| `max_image_bytes` | 10485760（10 MiB） | `core.MaxMissionImageBytes = 10 << 20`；Swift 图片校验同样 `10 << 20` |
| `max_command_text_bytes` | 32768（32 KiB） | `internal/core/hooks.go` `maxDispatchPromptBytes`、`internal/core/sync.go` `maxPostMessageBytes`、`protocol.MaxHandoffPromptBytes` 均为 `32 << 10` |
| `max_proposal_count` | 3 | `internal/adapter/proposal.go` `maxDispatchProposalsPerReply = 3`；Swift `dispatchProposals` 同样上限 3 |

- **兼容边界**：结构化字段只增不改，旧客户端忽略未知字段；SQLite schema 仍为
  `user_version = 6`（15 张业务表），Wave 7 未新增迁移；远程 `/v0/*` 仍恰好 20 条路由，
  Wave 7 未增删路由。

## 18. Wave 7f 安全收口、议题秒切性能与只读 WAL 叠加（细节）

### 18.1 Wave 7f 安全与一致性

- **启动与急停仲裁**：`internal/adapter` 的 `runControl` 用同一把锁串行化 `stop()` 与
  `startManagedCommand`；`stop()` 先锁存取消，迟到的 `cmd.Start` 不再创建子进程；已启动
  子进程在释放锁前登记终止句柄，并发急停仍能终止整个进程组。`Stop` 先吊销全部内存能力
  令牌，再在独立且有界的上下文内推进 epoch、持久化 `stopped=true`、作废未决 gate、active
  lease 与待处理提案，并唤醒执行器取消。HTTP `POST /v0/stop` 改走 `StopCommand`，按
  `(device, msg_id)` 幂等；重放旧回执不会停掉 `rearm` 后的新代次。
- **fail-closed 全入口拦截**：`Stop`/`StopCommand` 持久化失败时锁存进程级 `failClosed`；
  `Hub` 的命令入口（`rearm` 除外）、派发、审批、门禁消费、租约与执行生命周期及 admin
  报告入口均返回 `STOPPED`。只有一次新的、非重放的 `rearm` 提交成功后才清除锁存。
- **租约归属校验**：`RenewLease`（及 `RenewWorkspaceLease` 薄封装）要求 lease 状态 active、
  未过期且 epoch、fence、owner session/turn 全部匹配，并校验 owner session 仍为活动会话、
  `active_turn_id` 与 run 仍 active；不匹配时返回 `LEASE_STALE`/`LEASE_EXPIRED` 等错误，
  不会签发新 fence。
- **审批工作区范围摘要**：`workspace_scope.go` 对绑定中的 `primary_path`、规范化排序去重后
  的 `extra_paths` 与 `provider_hints` 计算冻结的 `wsscope:v1:` SHA-256 摘要（无绑定用固定
  `wsscope:v1:unbound` 哨兵）；摘要写入派发意图、审批 subject 与 `WorkspaceScopeDigest`
  作业字段。审批、handoff 与 elevated retry 消费前复核摘要，绑定在审批后变化即返回
  `STALE_GENERATION`，旧审批不能重定向到新目录。
- **客户端 `pairingEpoch` 跨服隔离**：`PigeonStore` 以严格单调递增的 `pairingEpoch` 标识
  每次配对建立、解除或当前凭据被 401 撤销；配对/解绑先推进 epoch 并重建 HTTP/WS 连接。
  异步结果、错误与图片/APNs 上传回执携带发起时 epoch，旧 epoch 的结果被静默丢弃，迟到的
  401 不会清除新凭据或改写新服务端状态。
- **HTTP 读/控通道拆分**：`PigeonHTTPClient` 持有独立 read/control 两个 `URLSession`；
  `resetConnections()` 只重建并取消读通道，在途 `POST /v0/commands` 与 `POST /v0/stop`
  保持运行；配对变更时两条通道一起重建。
- **状态单调合并**：`PigeonReducer` 对所有事件投影顶层 `mission_rev` 先做单调合并；快照
  实体按 `rev` 取新；control 以 `(epoch, rev)` 为序；gate、role、workspace 等按各自 `rev`
  单调推进。迟到快照、旧回执与乱序事件不会回退本地投影，`STALE_REV`/`STALE_EPOCH` 只触发
  补读而不移动游标。

### 18.2 三端议题秒切优化

- **长消息解析前折叠**：`MessageBodyCollapsePolicy.standard`（1,500 字符 / 18 行，至少省
  300 字符或 6 行才折叠）按消息 kind 判断可折叠性，并生成保留围栏闭合、引用与列表前缀的
  纯文本预览；仅 Markdown 正文消息适用，人类备忘、审批卡、产物卡、派发与进度行不折叠。
  `MessageRowDisplayModel` 只把折叠态的 `displayBodyText` 交给 `MarkdownMessageView`，
  因此折叠时不会解析完整长文；`copyText` 与快速转派仍取完整 `rawBodyText`，展开后渲染全文。
- **首屏 12 条**：`MissionChatWindowSlice.defaultLimit = 12`（原 25），每次「显示更早」仍展开
  25 条；继续使用非懒加载 `VStack` 与底部哨兵。
- **Markdown 缓存扩容**：块解析缓存 256 项、行内格式化缓存 2048 项，两者总成本上限均为
  8 MB，并保留命中/未命中统计供测试验证。
- **视图等值隔离**：`MissionTimelineView` 与 `MessageRow` 均实现 `Equatable`，相等性只比较
  渲染所需数据（行还比较容器宽度），忽略父视图重建产生的新闭包；`MissionTimelineView`
  与逐行 `MessageRow` 都通过 `.equatable()` 阻止无关父级刷新重建可见行。
- **O(N+M) 投影**：`MessageStreamProjection.visibleMessages` 先以 session id 建一次字典
  （保留重复 id 的 first-wins 语义），再单趟遍历消息并按角色维护 pending progress，整体
  为 O(N+M)；`MessageRowDisplayModel.make` 复用父级预建的 `sessionsByID`，不再逐行扫描
  全部 sessions。

### 18.3 只读 WAL 叠加 VFS 与写锁即时复核

- **零污染 WAL 读取**：`internal/rosqlite.OpenImmutable` 保持唯一导出的只读打开 API 与
  `mode=ro&immutable=1`，另通过进程级 `sync.Once` 调用 `vfs.New(walOverlayRootFS{})` 注册
  一次只读叠加 VFS（生命周期与进程一致，不使用 `vfs.Register`）；它解析 `-wal` 头与已提交
  帧，按页叠加到主库只读视图，不创建 WAL 索引或任何 sidecar、不改动磁盘文件；WAL 缺失或
  不可用时回退纯主库文件，连接数仍固定为 1。
- **静态禁写守卫**：`internal/archguard` 审计 rosqlite 只允许白名单导入（含
  `modernc.org/sqlite/vfs`），静态禁止写能力 `os.*` 选择器与 `vfs.Register`，同时继续要求
  唯一 `sql.Open("sqlite", ...)`、`RawQuery` 为 immutable 字面量、禁止 `sql.OpenDB` 与 SQL
  写关键字。
- **agy WAL 缓存戳**：observer 的 `agySummaryCache` 除主库 mtime/size 外还记录 `-wal` 的
  mtime/size；WAL 因提交帧增长而变化而主库未变时也会使缓存失效并重读，避免运行状态或终态
  读旧。
- **写锁前即时复核**：`internal/adapter/execute.go` 在 `workspace`/`elevated_once` 派发发现
  同工作区存在其他 running 会话（排除本管理器管理的只读 run）时，先对每个阻塞会话调用
  `Observer.RefreshBindingNow`（沿用普通 poll 的 baseline、dedupe、ownership 门禁，不补写
  历史、不推送），再重查权威列表；仍阻塞才返回 `LEASE_BUSY`，错误详情包含对方角色名，跨
  议题时另附议题名（同议题只含角色名）。

### 18.4 当前测试基线

- **Go**：`func Test` 实测 **446 个**，分布在 58 个 `_test.go`，覆盖 17 个带测试的包；
  `t.Parallel()`、`testing.Short()`、`TestMain` 与 build tag 均为 0，全量 `-race` 串行执行。
- **Swift**：`func test*` 实测 **399 个**，位于 23 个含测试的 XCTest 文件（另有
  `TestSupport.swift`、`IntegrationHarness.swift`、`MarkdownPayloadFixture.swift` 3 个纯
  支撑文件，共 26 个 `.swift`）；无 Swift Testing `@Test`。

口径来源：`internal/store/schema.go`、`internal/api/server.go`、`internal/protocol/*`、
`internal/core/*`、`internal/adapter/*`、`internal/discovery/*`、`internal/observer/*`、
`internal/telemetry/*`、`internal/quota/*`、`internal/apns/*`、`internal/engine/*`、
`internal/rosqlite/*`、`internal/pollcache/*`、`internal/archguard/*`、`cmd/pigeond/*`、
`apple/Packages/PigeonKit`、`apple/PigeonApp`、`scripts/pigeon-pair.sh`、
`testdata/contracts/report_done_fixtures.json` 与
`docs/wave7-architecture-review/00-summary-and-roadmap.md`、Wave 7f 新增的
`internal/observer/*`、`internal/adapter/execute.go`、`internal/rosqlite/wal*_test.go` 与
Swift 的 `ComposerIsolationTests.swift`、`MarkdownPerformanceTests.swift`、
`MessageBodyCollapsePolicyTests.swift`、`MissionChatEquatableTests.swift`，以及
2027-01-01 全量 Go/Swift 验收输出。
